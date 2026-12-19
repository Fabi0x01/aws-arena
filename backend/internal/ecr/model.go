package ecr

type Tag struct {
	Key   string `json:"Key"`
	Value string `json:"Value"`
}

type ImageScanningConfig struct {
	ScanOnPush bool `json:"scanOnPush"`
}

type ImageScanStatus struct {
	Status      string `json:"status"`
	Description string `json:"description,omitempty"`
}

type ImageScanFindingsSummary struct {
	ImageScanCompletedAt         float64        `json:"imageScanCompletedAt"`
	VulnerabilitySourceUpdatedAt float64        `json:"vulnerabilitySourceUpdatedAt"`
	FindingSeverityCounts        map[string]int `json:"findingSeverityCounts"`
}

type ImageScanFinding struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Uri         string `json:"uri,omitempty"`
	Severity    string `json:"severity"`
}

type ImageScanFindings struct {
	ImageScanCompletedAt         float64            `json:"imageScanCompletedAt"`
	VulnerabilitySourceUpdatedAt float64            `json:"vulnerabilitySourceUpdatedAt"`
	Findings                     []ImageScanFinding `json:"findings"`
	FindingSeverityCounts        map[string]int     `json:"findingSeverityCounts"`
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
	LifecyclePolicyText        string              `json:"-"`
	Tags                       map[string]string   `json:"-"`
}

type persistedRepository struct {
	Repository
	InternalLifecyclePolicyText string            `json:"_lifecycle_policy_text,omitempty"`
	InternalTags                map[string]string `json:"_tags,omitempty"`
}

func (p persistedRepository) toRepository(acct, reg string) Repository {
	r := p.Repository
	r.AccountID = acct
	r.Region = reg
	r.LifecyclePolicyText = p.InternalLifecyclePolicyText
	r.Tags = p.InternalTags
	return r
}

func fromRepository(r Repository) persistedRepository {
	return persistedRepository{
		Repository:                  r,
		InternalLifecyclePolicyText: r.LifecyclePolicyText,
		InternalTags:                r.Tags,
	}
}

type ImageRecord struct {
	RegistryId               string                    `json:"registryId"`
	RepositoryName           string                    `json:"repositoryName"`
	ImageDigest              string                    `json:"imageDigest"`
	ImageTags                []string                  `json:"imageTags,omitempty"`
	ImageSizeInBytes         int64                     `json:"imageSizeInBytes"`
	ImagePushedAt            float64                   `json:"imagePushedAt"`
	ImageManifestMediaType   string                    `json:"imageManifestMediaType,omitempty"`
	ArtifactMediaType        string                    `json:"artifactMediaType,omitempty"`
	ImageScanStatus          *ImageScanStatus          `json:"imageScanStatus,omitempty"`
	ImageScanFindingsSummary *ImageScanFindingsSummary `json:"imageScanFindingsSummary,omitempty"`
	ScanFindings             *ImageScanFindings        `json:"-"`
}

type persistedImageRecord struct {
	ImageRecord
	InternalScanFindings *ImageScanFindings `json:"_scan_findings,omitempty"`
}

func (p persistedImageRecord) toImageRecord() ImageRecord {
	rec := p.ImageRecord
	rec.ScanFindings = p.InternalScanFindings
	return rec
}

func fromImageRecord(rec ImageRecord) persistedImageRecord {
	return persistedImageRecord{
		ImageRecord:          rec,
		InternalScanFindings: rec.ScanFindings,
	}
}

type ImageIdentifier struct {
	ImageDigest string `json:"imageDigest,omitempty"`
	ImageTag    string `json:"imageTag,omitempty"`
}
