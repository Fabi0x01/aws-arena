package sso

type Instance struct {
	InstanceArn     string `json:"InstanceArn"`
	IdentityStoreID string `json:"IdentityStoreId"`
	Name            string `json:"Name,omitempty"`
	Status          string `json:"Status"`
	CreatedDate     string `json:"CreatedDate"`
}

type PermissionSet struct {
	PermissionSetArn    string   `json:"PermissionSetArn"`
	Name                string   `json:"Name"`
	Description         string   `json:"Description,omitempty"`
	SessionDuration     string   `json:"SessionDuration,omitempty"`
	RelayState          string   `json:"RelayState,omitempty"`
	ManagedPolicies     []string `json:"ManagedPolicies,omitempty"`
	InlinePolicy        string   `json:"InlinePolicy,omitempty"`
	PermissionsBoundary string   `json:"PermissionsBoundary,omitempty"`
	CreatedDate         string   `json:"CreatedDate"`
}

type AccountAssignment struct {
	InstanceArn      string `json:"InstanceArn"`
	AccountID        string `json:"AccountId"`
	PermissionSetArn string `json:"PermissionSetArn"`
	PrincipalType    string `json:"PrincipalType"`
	PrincipalID      string `json:"PrincipalId"`
	RoleArn          string `json:"RoleArn,omitempty"`
	CreatedDate      string `json:"CreatedDate"`
}

type IdentityUser struct {
	UserID          string `json:"UserId"`
	IdentityStoreID string `json:"IdentityStoreId"`
	UserName        string `json:"UserName"`
	DisplayName     string `json:"DisplayName,omitempty"`
	Email           string `json:"Email,omitempty"`
	CreatedDate     string `json:"CreatedDate"`
}

type IdentityGroup struct {
	GroupID         string `json:"GroupId"`
	IdentityStoreID string `json:"IdentityStoreId"`
	DisplayName     string `json:"DisplayName"`
	Description     string `json:"Description,omitempty"`
	CreatedDate     string `json:"CreatedDate"`
}

type GroupMembership struct {
	MembershipID    string `json:"MembershipId"`
	IdentityStoreID string `json:"IdentityStoreId"`
	GroupID         string `json:"GroupId"`
	MemberUserID    string `json:"MemberUserId"`
}
