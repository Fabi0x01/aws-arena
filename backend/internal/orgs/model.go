package orgs

// Organization represents an AWS Organizations entity.
type Organization struct {
	ID                   string       `json:"Id"`
	Arn                  string       `json:"Arn"`
	FeatureSet           string       `json:"FeatureSet"`
	MasterAccountArn     string       `json:"MasterAccountArn"`
	MasterAccountID      string       `json:"MasterAccountId"`
	MasterAccountEmail   string       `json:"MasterAccountEmail"`
	AvailablePolicyTypes []PolicyType `json:"AvailablePolicyTypes"`
}

type PolicyType struct {
	Type   string `json:"Type"`
	Status string `json:"Status"`
}

type Root struct {
	ID          string       `json:"Id"`
	Arn         string       `json:"Arn"`
	Name        string       `json:"Name"`
	PolicyTypes []PolicyType `json:"PolicyTypes"`
}

type OrganizationalUnit struct {
	ID       string `json:"Id"`
	Arn      string `json:"Arn"`
	Name     string `json:"Name"`
	ParentID string `json:"-"`
}

type Account struct {
	ID              string  `json:"Id"`
	Arn             string  `json:"Arn"`
	Email           string  `json:"Email"`
	Name            string  `json:"Name"`
	Status          string  `json:"Status"`
	JoinedMethod    string  `json:"JoinedMethod"`
	JoinedTimestamp float64 `json:"JoinedTimestamp"`
	ParentID        string  `json:"-"`
}

type CreateAccountStatus struct {
	ID                 string  `json:"Id"`
	AccountName        string  `json:"AccountName"`
	State              string  `json:"State"`
	AccountID          string  `json:"AccountId,omitempty"`
	FailureReason      string  `json:"FailureReason,omitempty"`
	RequestedTimestamp float64 `json:"RequestedTimestamp"`
	CompletedTimestamp float64 `json:"CompletedTimestamp,omitempty"`
}

type PolicySummary struct {
	ID          string `json:"Id"`
	Arn         string `json:"Arn"`
	Name        string `json:"Name"`
	Description string `json:"Description,omitempty"`
	Type        string `json:"Type"`
	AwsManaged  bool   `json:"AwsManaged"`
}

type Policy struct {
	PolicySummary PolicySummary `json:"PolicySummary"`
	Content       string        `json:"Content"`
}

type PolicyTargetSummary struct {
	TargetID string `json:"TargetId"`
	Arn      string `json:"Arn"`
	Name     string `json:"Name"`
	Type     string `json:"Type"` // ROOT | ORGANIZATIONAL_UNIT | ACCOUNT
}

type Parent struct {
	ID   string `json:"Id"`
	Type string `json:"Type"` // ROOT | ORGANIZATIONAL_UNIT
}

type Attachment struct {
	PolicyID string `json:"policy_id"`
	TargetID string `json:"target_id"`
}
