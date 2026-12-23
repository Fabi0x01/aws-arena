package ram

type ResourceShare struct {
	ResourceShareArn        string            `json:"resourceShareArn"`
	Name                    string            `json:"name"`
	OwningAccountId         string            `json:"owningAccountId"`
	AllowExternalPrincipals bool              `json:"allowExternalPrincipals"`
	Status                  string            `json:"status"`
	CreationTime            float64           `json:"creationTime"`
	LastUpdatedTime         float64           `json:"lastUpdatedTime"`
	FeatureSet              string            `json:"featureSet,omitempty"`
	Tags                    map[string]string `json:"tags,omitempty"`
}

type Association struct {
	ResourceShareArn string  `json:"resourceShareArn"`
	AssociatedEntity string  `json:"associatedEntity"`
	AssociationType  string  `json:"associationType"` // RESOURCE | PRINCIPAL
	Status           string  `json:"status"`
	ResourceType     string  `json:"resourceType,omitempty"`
	CreationTime     float64 `json:"creationTime,omitempty"`
}

type ResourceShareInvitation struct {
	ResourceShareInvitationArn string        `json:"resourceShareInvitationArn"`
	ResourceShareName          string        `json:"resourceShareName"`
	ResourceShareArn           string        `json:"resourceShareArn"`
	SenderAccountId            string        `json:"senderAccountId"`
	ReceiverAccountId          string        `json:"receiverAccountId"`
	InvitationTimestamp        float64       `json:"invitationTimestamp"`
	Status                     string        `json:"status"` // PENDING | ACCEPTED | REJECTED
	ResourceShareAssociations  []Association `json:"resourceShareAssociations,omitempty"`
}
