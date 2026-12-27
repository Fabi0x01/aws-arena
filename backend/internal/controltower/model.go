package controltower

type ControlDefinition struct {
	Identifier  string `json:"identifier"`
	Name        string `json:"name"`
	Behavior    string `json:"behavior"` // PREVENTIVE | DETECTIVE
	Severity    string `json:"severity"` // HIGH | MEDIUM | LOW
	Description string `json:"description"`
	SCPDocument string `json:"-"`
}

type LandingZone struct {
	Arn          string   `json:"arn"`
	Version      string   `json:"version"`
	Status       string   `json:"status"` // ACTIVE
	RootID       string   `json:"root_id"`
	SecurityOU   string   `json:"security_ou_id"`
	SandboxOU    string   `json:"sandbox_ou_id"`
	CoreAccounts []string `json:"core_accounts"`
	Regions      []string `json:"regions"`
	UpdatedAt    string   `json:"updated_at"`
}

type EnabledControl struct {
	Arn               string `json:"arn"`
	ControlIdentifier string `json:"controlIdentifier"`
	TargetIdentifier  string `json:"targetIdentifier"`
	TargetOUID        string `json:"target_ou_id"`
	Behavior          string `json:"behavior"`
	PolicyID          string `json:"policy_id,omitempty"`
	Status            string `json:"status"` // SUCCEEDED
	EnabledAt         string `json:"enabled_at"`
}

type ComplianceFinding struct {
	ControlIdentifier string `json:"control_identifier"`
	ControlName       string `json:"control_name"`
	TargetOUID        string `json:"target_ou_id"`
	AccountID         string `json:"account_id"`
	ResourceID        string `json:"resource_id"`
	Status            string `json:"status"` // COMPLIANT | NON_COMPLIANT
	Message           string `json:"message"`
}

type BaselineDefinition struct {
	Arn         string `json:"arn"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type EnabledBaseline struct {
	Arn                string   `json:"arn"`
	BaselineIdentifier string   `json:"baselineIdentifier"`
	BaselineVersion    string   `json:"baselineVersion"`
	TargetIdentifier   string   `json:"targetIdentifier"`
	TargetOUID         string   `json:"target_ou_id"`
	PolicyID           string   `json:"policy_id,omitempty"`
	EnabledControls    []string `json:"enabled_controls,omitempty"`
	Status             string   `json:"status"` // SUCCEEDED
	EnabledAt          string   `json:"enabled_at"`
}

type ControlOperation struct {
	OperationIdentifier string `json:"operationIdentifier"`
	OperationType       string `json:"operationType"`
	Status              string `json:"status"` // SUCCEEDED | FAILED
	StartTime           string `json:"startTime"`
	EndTime             string `json:"endTime"`
	StatusMessage       string `json:"statusMessage,omitempty"`
}
