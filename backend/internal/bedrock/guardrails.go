package bedrock

import (
	"regexp"
	"strings"
)

// WordConfig defines a custom blocked word/phrase.
type WordConfig struct {
	Text string `json:"text"`
}

// ManagedWordsConfig enables an AWS managed word list (e.g. PROFANITY).
type ManagedWordsConfig struct {
	Type string `json:"type"`
}

// WordPolicyConfig configures word filtering on a Guardrail.
type WordPolicyConfig struct {
	WordsConfig        []WordConfig         `json:"wordsConfig,omitempty"`
	ManagedWordLists   []ManagedWordsConfig `json:"managedWordListsConfig,omitempty"`
}

// TopicConfig defines a denied topic with name, definition, and optional keywords/examples.
type TopicConfig struct {
	Name       string   `json:"name"`
	Definition string   `json:"definition,omitempty"`
	Examples   []string `json:"examples,omitempty"`
	Type       string   `json:"type,omitempty"` // DENY
}

// TopicPolicyConfig configures denied topics on a Guardrail.
type TopicPolicyConfig struct {
	TopicsConfig []TopicConfig `json:"topicsConfig,omitempty"`
}

// PIIEntityConfig configures handling of a PII entity type.
type PIIEntityConfig struct {
	Type   string `json:"type"`   // EMAIL, PHONE, SSN, CREDIT_DEBIT_CARD_NUMBER, AWS_ACCESS_KEY
	Action string `json:"action"` // BLOCK or ANONYMIZE
}

// RegexConfig configures custom regex PII filtering.
type RegexConfig struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Pattern     string `json:"pattern"`
	Action      string `json:"action"` // BLOCK or ANONYMIZE
}

// SensitiveInfoPolicyConfig configures PII and regex detection on a Guardrail.
type SensitiveInfoPolicyConfig struct {
	PiiEntitiesConfig []PIIEntityConfig `json:"piiEntitiesConfig,omitempty"`
	RegexesConfig     []RegexConfig     `json:"regexesConfig,omitempty"`
}

// GuardrailEvalResult holds the real evaluation output for ApplyGuardrail / Converse.
type GuardrailEvalResult struct {
	Action      string           `json:"action"` // NONE or GUARDRAIL_INTERVENED
	OutputText  string           `json:"outputText"`
	Blocked     bool             `json:"blocked"`
	Assessments []map[string]any `json:"assessments"`
}

var (
	piiPatterns = map[string]*regexp.Regexp{
		"EMAIL":                    regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}`),
		"PHONE":                    regexp.MustCompile(`\b(?:\+?\d{1,3}[\s\-]?)?(?:\(\d{2,3}\)|\d{2,3})[\s\-]?\d{3,4}[\s\-]?\d{4}\b`),
		"SSN":                      regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`),
		"CREDIT_DEBIT_CARD_NUMBER": regexp.MustCompile(`\b(?:\d{4}[\s\-]?){3}\d{4}\b`),
		"AWS_ACCESS_KEY":           regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
	}
	managedProfanityWords = []string{"damn", "hell", "crap", "bastard", "idiot", "shit", "fuck"}
)

// EvaluateGuardrail applies word, topic, and PII/regex policies to text.
// source should be "INPUT" or "OUTPUT".
func EvaluateGuardrail(gr *Guardrail, source, text string) GuardrailEvalResult {
	res := GuardrailEvalResult{
		Action:      "NONE",
		OutputText:  text,
		Assessments: []map[string]any{},
	}
	if gr == nil || text == "" {
		return res
	}

	lower := strings.ToLower(text)
	assessment := map[string]any{}
	intervened := false
	blocked := false
	outText := text

	// 1. Word policy
	var customMatches []map[string]any
	var managedMatches []map[string]any
	if gr.WordPolicyConfig != nil {
		for _, w := range gr.WordPolicyConfig.WordsConfig {
			term := strings.TrimSpace(w.Text)
			if term == "" {
				continue
			}
			if strings.Contains(lower, strings.ToLower(term)) {
				customMatches = append(customMatches, map[string]any{
					"match":  term,
					"action": "BLOCKED",
				})
				intervened = true
				blocked = true
			}
		}
		for _, ml := range gr.WordPolicyConfig.ManagedWordLists {
			if strings.EqualFold(ml.Type, "PROFANITY") {
				for _, pw := range managedProfanityWords {
					re := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(pw) + `\b`)
					if re.MatchString(text) {
						managedMatches = append(managedMatches, map[string]any{
							"match":  pw,
							"type":   "PROFANITY",
							"action": "BLOCKED",
						})
						intervened = true
						blocked = true
					}
				}
			}
		}
	}
	if len(customMatches) > 0 || len(managedMatches) > 0 {
		wp := map[string]any{}
		if len(customMatches) > 0 {
			wp["customWords"] = customMatches
		}
		if len(managedMatches) > 0 {
			wp["managedWordLists"] = managedMatches
		}
		assessment["wordPolicy"] = wp
	}

	// 2. Topic policy (matches topic name keywords or example phrases)
	var topicMatches []map[string]any
	if gr.TopicPolicyConfig != nil {
		for _, t := range gr.TopicPolicyConfig.TopicsConfig {
			if t.Type != "" && !strings.EqualFold(t.Type, "DENY") {
				continue
			}
			matched := false
			if t.Name != "" && strings.Contains(lower, strings.ToLower(strings.TrimSpace(t.Name))) {
				matched = true
			}
			if !matched {
				for _, ex := range t.Examples {
					exTrim := strings.TrimSpace(ex)
					if exTrim != "" && strings.Contains(lower, strings.ToLower(exTrim)) {
						matched = true
						break
					}
				}
			}
			if matched {
				topicMatches = append(topicMatches, map[string]any{
					"name":   t.Name,
					"type":   "DENY",
					"action": "BLOCKED",
				})
				intervened = true
				blocked = true
			}
		}
	}
	if len(topicMatches) > 0 {
		assessment["topicPolicy"] = map[string]any{"topics": topicMatches}
	}

	// 3. Sensitive information (PII + custom regexes)
	var piiMatches []map[string]any
	var regexMatches []map[string]any
	if gr.SensitiveInformationPolicyConfig != nil {
		for _, pc := range gr.SensitiveInformationPolicyConfig.PiiEntitiesConfig {
			re, ok := piiPatterns[strings.ToUpper(strings.TrimSpace(pc.Type))]
			if !ok {
				continue
			}
			found := re.FindAllString(outText, -1)
			if len(found) == 0 {
				continue
			}
			action := strings.ToUpper(strings.TrimSpace(pc.Action))
			if action == "" {
				action = "BLOCK"
			}
			for _, m := range found {
				piiMatches = append(piiMatches, map[string]any{
					"type":   strings.ToUpper(pc.Type),
					"match":  m,
					"action": action + "ED",
				})
			}
			intervened = true
			if action == "ANONYMIZE" {
				outText = re.ReplaceAllString(outText, "["+strings.ToUpper(pc.Type)+"]")
			} else {
				blocked = true
			}
		}
		for _, rc := range gr.SensitiveInformationPolicyConfig.RegexesConfig {
			if strings.TrimSpace(rc.Pattern) == "" {
				continue
			}
			re, err := regexp.Compile(rc.Pattern)
			if err != nil {
				continue
			}
			found := re.FindAllString(outText, -1)
			if len(found) == 0 {
				continue
			}
			action := strings.ToUpper(strings.TrimSpace(rc.Action))
			if action == "" {
				action = "BLOCK"
			}
			for _, m := range found {
				regexMatches = append(regexMatches, map[string]any{
					"name":   rc.Name,
					"match":  m,
					"action": action + "ED",
					"regex":  rc.Pattern,
				})
			}
			intervened = true
			if action == "ANONYMIZE" {
				outText = re.ReplaceAllString(outText, "["+strings.ToUpper(rc.Name)+"]")
			} else {
				blocked = true
			}
		}
	}
	if len(piiMatches) > 0 || len(regexMatches) > 0 {
		sp := map[string]any{}
		if len(piiMatches) > 0 {
			sp["piiEntities"] = piiMatches
		}
		if len(regexMatches) > 0 {
			sp["regexes"] = regexMatches
		}
		assessment["sensitiveInformationPolicy"] = sp
	}

	if intervened {
		res.Action = "GUARDRAIL_INTERVENED"
		res.Assessments = append(res.Assessments, assessment)
		if blocked {
			res.Blocked = true
			if strings.EqualFold(source, "OUTPUT") {
				if gr.BlockedOutputsMessaging != "" {
					res.OutputText = gr.BlockedOutputsMessaging
				} else {
					res.OutputText = "Sorry, the model response cannot be displayed because it violated a guardrail policy."
				}
			} else {
				if gr.BlockedInputMessaging != "" {
					res.OutputText = gr.BlockedInputMessaging
				} else {
					res.OutputText = "Sorry, the model cannot answer this question because it violated a guardrail policy."
				}
			}
		} else {
			res.OutputText = outText
		}
	}
	return res
}
