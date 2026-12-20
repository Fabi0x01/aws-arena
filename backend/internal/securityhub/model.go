package securityhub

type Severity struct {
	Label      string `json:"Label"` // CRITICAL | HIGH | MEDIUM | LOW | INFORMATIONAL
	Normalized int    `json:"Normalized"`
}

type Workflow struct {
	Status string `json:"Status"` // NEW | NOTIFIED | SUPPRESSED | RESOLVED
}

type Note struct {
	Text      string `json:"Text"`
	UpdatedBy string `json:"UpdatedBy,omitempty"`
	UpdatedAt string `json:"UpdatedAt,omitempty"`
}

type Compliance struct {
	Status string `json:"Status"` // PASSED | FAILED | WARNING | NOT_AVAILABLE
}

type Resource struct {
	Type   string `json:"Type"`
	ID     string `json:"Id"`
	Region string `json:"Region,omitempty"`
}

type Finding struct {
	SchemaVersion string     `json:"SchemaVersion"`
	ID            string     `json:"Id"`
	ProductArn    string     `json:"ProductArn"`
	GeneratorId   string     `json:"GeneratorId"`
	AwsAccountId  string     `json:"AwsAccountId"`
	Region        string     `json:"Region"`
	Title         string     `json:"Title"`
	Description   string     `json:"Description"`
	Severity      Severity   `json:"Severity"`
	Compliance    Compliance `json:"Compliance"`
	Workflow      Workflow   `json:"Workflow"`
	Note          *Note      `json:"Note,omitempty"`
	Resources     []Resource `json:"Resources,omitempty"`
	RecordState   string     `json:"RecordState"`
	CreatedAt     string     `json:"CreatedAt"`
	UpdatedAt     string     `json:"UpdatedAt"`
}

type StandardSubscription struct {
	StandardsSubscriptionArn string `json:"StandardsSubscriptionArn"`
	StandardsArn             string `json:"StandardsArn"`
	StandardsStatus          string `json:"StandardsStatus"` // READY
}

type ControlDef struct {
	ID          string
	Title       string
	Description string
	Severity    string
	Standard    string // fsbp | cis
}

type ControlState struct {
	StandardsControlArn string `json:"StandardsControlArn"`
	ControlId           string `json:"ControlId"`
	Title               string `json:"Title"`
	Description         string `json:"Description"`
	ControlStatus       string `json:"ControlStatus"` // ENABLED | DISABLED
	DisabledReason      string `json:"DisabledReason,omitempty"`
	SeverityRating      string `json:"SeverityRating"`
}

type HubState struct {
	Enabled      bool   `json:"enabled"`
	SubscribedAt string `json:"subscribed_at"`
	HubArn       string `json:"hub_arn"`
}
