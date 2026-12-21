package lambda

type CodeSpec struct {
	ZipFile         string `json:"ZipFile,omitempty"` // base64-encoded zip
	ImageUri        string `json:"ImageUri,omitempty"`
	S3Bucket        string `json:"S3Bucket,omitempty"`
	S3Key           string `json:"S3Key,omitempty"`
	S3ObjectVersion string `json:"S3ObjectVersion,omitempty"`
}

type VpcConfig struct {
	SubnetIds        []string `json:"SubnetIds,omitempty"`
	SecurityGroupIds []string `json:"SecurityGroupIds,omitempty"`
	VpcId            string   `json:"VpcId,omitempty"`
}

type FileSystemConfig struct {
	Arn            string `json:"Arn"`
	LocalMountPath string `json:"LocalMountPath"`
}

type Environment struct {
	Variables map[string]string `json:"Variables,omitempty"`
}

type LayerRef struct {
	Arn      string `json:"Arn"`
	CodeSize int64  `json:"CodeSize,omitempty"`
}

// LayerCode holds a resolved layer archive to extract into /opt.
type LayerCode struct {
	Arn      string
	ZipBytes []byte
	Sha256   string
}

type DeadLetterConfig struct {
	TargetArn string `json:"TargetArn,omitempty"`
}

type DestinationTarget struct {
	Destination string `json:"Destination,omitempty"`
}

type DestinationConfig struct {
	OnSuccess *DestinationTarget `json:"OnSuccess,omitempty"`
	OnFailure *DestinationTarget `json:"OnFailure,omitempty"`
}

type EventInvokeConfig struct {
	LastModified                 string             `json:"LastModified,omitempty"`
	FunctionArn                  string             `json:"FunctionArn,omitempty"`
	MaximumRetryAttempts         *int               `json:"MaximumRetryAttempts,omitempty"`
	MaximumEventAgeInSeconds     *int               `json:"MaximumEventAgeInSeconds,omitempty"`
	DestinationConfig            *DestinationConfig `json:"DestinationConfig,omitempty"`
}

type EventFilter struct {
	Pattern string `json:"Pattern"`
}

type FilterCriteria struct {
	Filters []EventFilter `json:"Filters,omitempty"`
}

type TracingConfig struct {
	Mode string `json:"Mode,omitempty"` // Active | PassThrough
}

type AliasRoutingConfig struct {
	AdditionalVersionWeights map[string]float64 `json:"AdditionalVersionWeights,omitempty"`
}

type FunctionConfig struct {
	FunctionName                 string            `json:"FunctionName"`
	FunctionArn                  string            `json:"FunctionArn"`
	AccountID                    string            `json:"AccountId,omitempty"`
	Region                       string            `json:"Region,omitempty"`
	Runtime                      string            `json:"Runtime,omitempty"`
	Role                         string            `json:"Role"`
	Handler                      string            `json:"Handler,omitempty"`
	Description                  string            `json:"Description,omitempty"`
	PackageType                  string            `json:"PackageType,omitempty"` // Zip | Image
	ImageUri                     string            `json:"ImageUri,omitempty"`
	Timeout                      int               `json:"Timeout"`
	MemorySize                   int               `json:"MemorySize"`
	CodeSize                     int64             `json:"CodeSize"`
	CodeSha256                   string            `json:"CodeSha256"`
	Version                      string            `json:"Version"`
	State                        string            `json:"State"`
	LastModified                 string            `json:"LastModified"`
	Environment                  Environment        `json:"Environment,omitempty"`
	VpcConfig                    VpcConfig          `json:"VpcConfig,omitempty"`
	FileSystemConfigs            []FileSystemConfig `json:"FileSystemConfigs,omitempty"`
	DeadLetterConfig             *DeadLetterConfig  `json:"DeadLetterConfig,omitempty"`
	TracingConfig                *TracingConfig     `json:"TracingConfig,omitempty"`
	ReservedConcurrentExecutions *int               `json:"ReservedConcurrentExecutions,omitempty"`
	Layers                       []LayerRef         `json:"Layers,omitempty"`
}

type AliasConfig struct {
	AliasArn        string              `json:"AliasArn"`
	Name            string              `json:"Name"`
	FunctionVersion string              `json:"FunctionVersion"`
	Description     string              `json:"Description,omitempty"`
	RevisionId      string              `json:"RevisionId,omitempty"`
	RoutingConfig   *AliasRoutingConfig `json:"RoutingConfig,omitempty"`
}

type FunctionUrlCors struct {
	AllowCredentials bool     `json:"AllowCredentials,omitempty"`
	AllowHeaders     []string `json:"AllowHeaders,omitempty"`
	AllowMethods     []string `json:"AllowMethods,omitempty"`
	AllowOrigins     []string `json:"AllowOrigins,omitempty"`
	ExposeHeaders    []string `json:"ExposeHeaders,omitempty"`
	MaxAge           int      `json:"MaxAge,omitempty"`
}

type FunctionUrlConfig struct {
	FunctionUrl      string           `json:"FunctionUrl"`
	FunctionArn      string           `json:"FunctionArn"`
	FunctionName     string           `json:"FunctionName,omitempty"`
	AccountID        string           `json:"AccountId,omitempty"`
	Region           string           `json:"Region,omitempty"`
	URLID            string           `json:"UrlId,omitempty"`
	AuthType         string           `json:"AuthType"` // NONE | AWS_IAM
	Cors             *FunctionUrlCors `json:"Cors,omitempty"`
	CreationTime     string           `json:"CreationTime"`
	LastModifiedTime string           `json:"LastModifiedTime"`
}

type LayerVersion struct {
	LayerArn           string   `json:"LayerArn"`
	LayerVersionArn    string   `json:"LayerVersionArn"`
	LayerName          string   `json:"LayerName,omitempty"`
	Version            int      `json:"Version"`
	Description        string   `json:"Description,omitempty"`
	CreatedDate        string   `json:"CreatedDate"`
	CompatibleRuntimes []string `json:"CompatibleRuntimes,omitempty"`
	CodeSize           int64    `json:"CodeSize,omitempty"`
	CodeSha256         string   `json:"CodeSha256,omitempty"`
}

type EventSourceMapping struct {
	UUID                      string          `json:"UUID"`
	AccountID                 string          `json:"AccountId,omitempty"`
	Region                    string          `json:"Region,omitempty"`
	EventSourceArn            string          `json:"EventSourceArn"`
	FunctionArn               string          `json:"FunctionArn"`
	FunctionName              string          `json:"FunctionName,omitempty"`
	BatchSize                 int             `json:"BatchSize"`
	State                     string          `json:"State"` // Enabled | Disabled
	StartingPosition          string          `json:"StartingPosition,omitempty"`
	StartingPositionTimestamp *float64        `json:"StartingPositionTimestamp,omitempty"`
	FilterCriteria            *FilterCriteria `json:"FilterCriteria,omitempty"`
	FunctionResponseTypes     []string        `json:"FunctionResponseTypes,omitempty"`
	LastModified              string          `json:"LastModified"`
}

type InvokeResult struct {
	StatusCode    int
	Payload       []byte
	FunctionError string
	LogTail       string // base64
}
