package resgroups

type Tag struct {
	Key   string `json:"Key"`
	Value string `json:"Value"`
}

type TaggedResource struct {
	ARN          string            `json:"ResourceARN"`
	ResourceType string            `json:"ResourceType"` // e.g. ec2:vpc, iam:role, lambda:function
	AccountID    string            `json:"AccountID"`
	Region       string            `json:"Region"`
	Tags         map[string]string `json:"Tags"`
}

type ResourceQuery struct {
	Type  string `json:"Type"`
	Query string `json:"Query"`
}

type Group struct {
	GroupArn      string            `json:"GroupArn"`
	Name          string            `json:"Name"`
	Description   string            `json:"Description,omitempty"`
	ResourceQuery *ResourceQuery    `json:"ResourceQuery,omitempty"`
	ExplicitARNs  []string          `json:"ExplicitARNs,omitempty"`
	Configuration []map[string]any  `json:"Configuration,omitempty"`
	Tags          map[string]string `json:"Tags,omitempty"`
}

type TagFilter struct {
	Key    string   `json:"Key"`
	Values []string `json:"Values,omitempty"`
}
