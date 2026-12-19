package lambda

type CodeSpec struct {
	ZipFile  string `json:"ZipFile,omitempty"` // base64-encoded zip
	ImageUri string `json:"ImageUri,omitempty"`
}

type VpcConfig struct {
	SubnetIds        []string `json:"SubnetIds,omitempty"`
	SecurityGroupIds []string `json:"SecurityGroupIds,omitempty"`
	VpcId            string   `json:"VpcId,omitempty"`
}

type Environment struct {
	Variables map[string]string `json:"Variables,omitempty"`
}

type FunctionConfig struct {
	FunctionName string      `json:"FunctionName"`
	FunctionArn  string      `json:"FunctionArn"`
	AccountID    string      `json:"AccountId,omitempty"`
	Region       string      `json:"Region,omitempty"`
	Runtime      string      `json:"Runtime,omitempty"`
	Role         string      `json:"Role"`
	Handler      string      `json:"Handler,omitempty"`
	Description  string      `json:"Description,omitempty"`
	PackageType  string      `json:"PackageType,omitempty"` // Zip | Image
	ImageUri     string      `json:"ImageUri,omitempty"`
	Timeout      int         `json:"Timeout"`
	MemorySize   int         `json:"MemorySize"`
	CodeSize     int64       `json:"CodeSize"`
	CodeSha256   string      `json:"CodeSha256"`
	Version      string      `json:"Version"`
	State        string      `json:"State"`
	LastModified string      `json:"LastModified"`
	Environment  Environment `json:"Environment,omitempty"`
	VpcConfig    VpcConfig   `json:"VpcConfig,omitempty"`
}

type EventSourceMapping struct {
	UUID           string `json:"UUID"`
	AccountID      string `json:"AccountId,omitempty"`
	Region         string `json:"Region,omitempty"`
	EventSourceArn string `json:"EventSourceArn"`
	FunctionArn    string `json:"FunctionArn"`
	FunctionName   string `json:"FunctionName,omitempty"`
	BatchSize      int    `json:"BatchSize"`
	State          string `json:"State"` // Enabled | Disabled
	LastModified   string `json:"LastModified"`
}

type InvokeResult struct {
	StatusCode    int
	Payload       []byte
	FunctionError string
	LogTail       string // base64
}
