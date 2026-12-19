package ecr

type ImageScanningConfig struct {
	ScanOnPush bool `json:"scanOnPush"`
}

type Repository struct {
	RepositoryArn              string              `json:"repositoryArn"`
	RegistryId                 string              `json:"registryId"`
	RepositoryName             string              `json:"repositoryName"`
	RepositoryUri              string              `json:"repositoryUri"`
	CreatedAt                  float64             `json:"createdAt"`
	ImageTagMutability         string              `json:"imageTagMutability"`
	ImageScanningConfiguration ImageScanningConfig `json:"imageScanningConfiguration"`
	AccountID                  string              `json:"-"`
	Region                     string              `json:"-"`
}

type ImageRecord struct {
	RegistryId             string   `json:"registryId"`
	RepositoryName         string   `json:"repositoryName"`
	ImageDigest            string   `json:"imageDigest"`
	ImageTags              []string `json:"imageTags,omitempty"`
	ImageSizeInBytes       int64    `json:"imageSizeInBytes"`
	ImagePushedAt          float64  `json:"imagePushedAt"`
	ImageManifestMediaType string   `json:"imageManifestMediaType,omitempty"`
	ArtifactMediaType      string   `json:"artifactMediaType,omitempty"`
}

type ImageIdentifier struct {
	ImageDigest string `json:"imageDigest,omitempty"`
	ImageTag    string `json:"imageTag,omitempty"`
}
