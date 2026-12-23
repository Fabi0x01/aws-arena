package billing

import "strings"

// PricingSKU represents a single canonical pricing entry shared by AWS Pricing,
// Cost Explorer, Budgets, Free Tier, and Cost & Usage Reports (CUR).
type PricingSKU struct {
	SKU              string
	ServiceCode      string
	ProductFamily    string
	Location         string
	Region           string
	InstanceType     string
	VolumeApiName    string
	UsageType        string
	Unit             string
	PricePerUnitUSD  float64
	Description      string
	FreeTierEligible bool
}

var defaultPricingCatalog = []PricingSKU{
	// AmazonEC2 instances
	{SKU: "EC2T2NANO0000001", ServiceCode: "AmazonEC2", ProductFamily: "Compute Instance", Location: "US East (N. Virginia)", Region: "us-east-1", InstanceType: "t2.nano", UsageType: "BoxUsage:t2.nano", Unit: "Hrs", PricePerUnitUSD: 0.0058, Description: "$0.0058 per On Demand Linux t2.nano Instance Hour"},
	{SKU: "EC2T2MICRO000002", ServiceCode: "AmazonEC2", ProductFamily: "Compute Instance", Location: "US East (N. Virginia)", Region: "us-east-1", InstanceType: "t2.micro", UsageType: "BoxUsage:t2.micro", Unit: "Hrs", PricePerUnitUSD: 0.0116, Description: "$0.0116 per On Demand Linux t2.micro Instance Hour", FreeTierEligible: true},
	{SKU: "EC2T2SMALL000003", ServiceCode: "AmazonEC2", ProductFamily: "Compute Instance", Location: "US East (N. Virginia)", Region: "us-east-1", InstanceType: "t2.small", UsageType: "BoxUsage:t2.small", Unit: "Hrs", PricePerUnitUSD: 0.0230, Description: "$0.0230 per On Demand Linux t2.small Instance Hour"},
	{SKU: "EC2T2MEDIUM00004", ServiceCode: "AmazonEC2", ProductFamily: "Compute Instance", Location: "US East (N. Virginia)", Region: "us-east-1", InstanceType: "t2.medium", UsageType: "BoxUsage:t2.medium", Unit: "Hrs", PricePerUnitUSD: 0.0464, Description: "$0.0464 per On Demand Linux t2.medium Instance Hour"},
	{SKU: "EC2T2LARGE000005", ServiceCode: "AmazonEC2", ProductFamily: "Compute Instance", Location: "US East (N. Virginia)", Region: "us-east-1", InstanceType: "t2.large", UsageType: "BoxUsage:t2.large", Unit: "Hrs", PricePerUnitUSD: 0.0928, Description: "$0.0928 per On Demand Linux t2.large Instance Hour"},
	{SKU: "EC2T3NANO0000006", ServiceCode: "AmazonEC2", ProductFamily: "Compute Instance", Location: "US East (N. Virginia)", Region: "us-east-1", InstanceType: "t3.nano", UsageType: "BoxUsage:t3.nano", Unit: "Hrs", PricePerUnitUSD: 0.0052, Description: "$0.0052 per On Demand Linux t3.nano Instance Hour"},
	{SKU: "EC2T3MICRO000007", ServiceCode: "AmazonEC2", ProductFamily: "Compute Instance", Location: "US East (N. Virginia)", Region: "us-east-1", InstanceType: "t3.micro", UsageType: "BoxUsage:t3.micro", Unit: "Hrs", PricePerUnitUSD: 0.0104, Description: "$0.0104 per On Demand Linux t3.micro Instance Hour", FreeTierEligible: true},
	{SKU: "EC2T3SMALL000008", ServiceCode: "AmazonEC2", ProductFamily: "Compute Instance", Location: "US East (N. Virginia)", Region: "us-east-1", InstanceType: "t3.small", UsageType: "BoxUsage:t3.small", Unit: "Hrs", PricePerUnitUSD: 0.0208, Description: "$0.0208 per On Demand Linux t3.small Instance Hour"},
	{SKU: "EC2T3MEDIUM00009", ServiceCode: "AmazonEC2", ProductFamily: "Compute Instance", Location: "US East (N. Virginia)", Region: "us-east-1", InstanceType: "t3.medium", UsageType: "BoxUsage:t3.medium", Unit: "Hrs", PricePerUnitUSD: 0.0416, Description: "$0.0416 per On Demand Linux t3.medium Instance Hour"},
	{SKU: "EC2T3LARGE000010", ServiceCode: "AmazonEC2", ProductFamily: "Compute Instance", Location: "US East (N. Virginia)", Region: "us-east-1", InstanceType: "t3.large", UsageType: "BoxUsage:t3.large", Unit: "Hrs", PricePerUnitUSD: 0.0832, Description: "$0.0832 per On Demand Linux t3.large Instance Hour"},
	{SKU: "EC2T3XLARGE00011", ServiceCode: "AmazonEC2", ProductFamily: "Compute Instance", Location: "US East (N. Virginia)", Region: "us-east-1", InstanceType: "t3.xlarge", UsageType: "BoxUsage:t3.xlarge", Unit: "Hrs", PricePerUnitUSD: 0.1664, Description: "$0.1664 per On Demand Linux t3.xlarge Instance Hour"},
	{SKU: "EC2T4GMICRO00012", ServiceCode: "AmazonEC2", ProductFamily: "Compute Instance", Location: "US East (N. Virginia)", Region: "us-east-1", InstanceType: "t4g.micro", UsageType: "BoxUsage:t4g.micro", Unit: "Hrs", PricePerUnitUSD: 0.0084, Description: "$0.0084 per On Demand Linux t4g.micro Instance Hour", FreeTierEligible: true},
	{SKU: "EC2M5LARGE000013", ServiceCode: "AmazonEC2", ProductFamily: "Compute Instance", Location: "US East (N. Virginia)", Region: "us-east-1", InstanceType: "m5.large", UsageType: "BoxUsage:m5.large", Unit: "Hrs", PricePerUnitUSD: 0.0960, Description: "$0.0960 per On Demand Linux m5.large Instance Hour"},
	{SKU: "EC2M5XLARGE00014", ServiceCode: "AmazonEC2", ProductFamily: "Compute Instance", Location: "US East (N. Virginia)", Region: "us-east-1", InstanceType: "m5.xlarge", UsageType: "BoxUsage:m5.xlarge", Unit: "Hrs", PricePerUnitUSD: 0.1920, Description: "$0.1920 per On Demand Linux m5.xlarge Instance Hour"},
	{SKU: "EC2C5LARGE000015", ServiceCode: "AmazonEC2", ProductFamily: "Compute Instance", Location: "US East (N. Virginia)", Region: "us-east-1", InstanceType: "c5.large", UsageType: "BoxUsage:c5.large", Unit: "Hrs", PricePerUnitUSD: 0.0850, Description: "$0.0850 per On Demand Linux c5.large Instance Hour"},
	{SKU: "EC2C5XLARGE00016", ServiceCode: "AmazonEC2", ProductFamily: "Compute Instance", Location: "US East (N. Virginia)", Region: "us-east-1", InstanceType: "c5.xlarge", UsageType: "BoxUsage:c5.xlarge", Unit: "Hrs", PricePerUnitUSD: 0.1700, Description: "$0.1700 per On Demand Linux c5.xlarge Instance Hour"},
	{SKU: "EC2R5LARGE000017", ServiceCode: "AmazonEC2", ProductFamily: "Compute Instance", Location: "US East (N. Virginia)", Region: "us-east-1", InstanceType: "r5.large", UsageType: "BoxUsage:r5.large", Unit: "Hrs", PricePerUnitUSD: 0.1260, Description: "$0.1260 per On Demand Linux r5.large Instance Hour"},

	// AmazonEC2 EBS volumes
	{SKU: "EBSGP30000000001", ServiceCode: "AmazonEC2", ProductFamily: "Storage", Location: "US East (N. Virginia)", Region: "us-east-1", VolumeApiName: "gp3", UsageType: "EBS:VolumeUsage.gp3", Unit: "GB-Mo", PricePerUnitUSD: 0.08, Description: "$0.08 per GB-month of General Purpose SSD (gp3) provisioned storage", FreeTierEligible: true},
	{SKU: "EBSGP20000000002", ServiceCode: "AmazonEC2", ProductFamily: "Storage", Location: "US East (N. Virginia)", Region: "us-east-1", VolumeApiName: "gp2", UsageType: "EBS:VolumeUsage.gp2", Unit: "GB-Mo", PricePerUnitUSD: 0.10, Description: "$0.10 per GB-month of General Purpose SSD (gp2) provisioned storage", FreeTierEligible: true},
	{SKU: "EBSIO10000000003", ServiceCode: "AmazonEC2", ProductFamily: "Storage", Location: "US East (N. Virginia)", Region: "us-east-1", VolumeApiName: "io1", UsageType: "EBS:VolumeUsage.piops", Unit: "GB-Mo", PricePerUnitUSD: 0.125, Description: "$0.125 per GB-month of Provisioned IOPS SSD (io1) storage"},
	{SKU: "EBSIO20000000004", ServiceCode: "AmazonEC2", ProductFamily: "Storage", Location: "US East (N. Virginia)", Region: "us-east-1", VolumeApiName: "io2", UsageType: "EBS:VolumeUsage.io2", Unit: "GB-Mo", PricePerUnitUSD: 0.125, Description: "$0.125 per GB-month of Provisioned IOPS SSD (io2) storage"},
	{SKU: "EBSST10000000005", ServiceCode: "AmazonEC2", ProductFamily: "Storage", Location: "US East (N. Virginia)", Region: "us-east-1", VolumeApiName: "st1", UsageType: "EBS:VolumeUsage.st1", Unit: "GB-Mo", PricePerUnitUSD: 0.045, Description: "$0.045 per GB-month of Throughput Optimized HDD (st1) storage"},
	{SKU: "EBSSC10000000006", ServiceCode: "AmazonEC2", ProductFamily: "Storage", Location: "US East (N. Virginia)", Region: "us-east-1", VolumeApiName: "sc1", UsageType: "EBS:VolumeUsage.sc1", Unit: "GB-Mo", PricePerUnitUSD: 0.015, Description: "$0.015 per GB-month of Cold HDD (sc1) storage"},

	// AmazonVPC
	{SKU: "VPCNATGW00000001", ServiceCode: "AmazonVPC", ProductFamily: "NAT Gateway", Location: "US East (N. Virginia)", Region: "us-east-1", UsageType: "NatGateway-Hours", Unit: "Hrs", PricePerUnitUSD: NATGatewayHourlyRate, Description: "$0.045 per NAT Gateway Hour"},
	{SKU: "VPCEIP0000000002", ServiceCode: "AmazonVPC", ProductFamily: "IP Address", Location: "US East (N. Virginia)", Region: "us-east-1", UsageType: "PublicIPv4:InUseAddress", Unit: "Hrs", PricePerUnitUSD: EIPHourlyRate, Description: "$0.005 per Elastic IPv4 Address Hour"},
	{SKU: "VPCTGW0000000003", ServiceCode: "AmazonVPC", ProductFamily: "Transit Gateway", Location: "US East (N. Virginia)", Region: "us-east-1", UsageType: "TransitGateway-Hours", Unit: "Hrs", PricePerUnitUSD: TGWHourlyRate, Description: "$0.05 per Transit Gateway Attachment Hour"},
	{SKU: "VPCEIFACE0000004", ServiceCode: "AmazonVPC", ProductFamily: "VpcEndpoint", Location: "US East (N. Virginia)", Region: "us-east-1", UsageType: "VpcEndpoint-Hours", Unit: "Hrs", PricePerUnitUSD: VPCEHourlyRate, Description: "$0.01 per Interface VPC Endpoint Hour"},

	// AWSELB
	{SKU: "ELBALB0000000001", ServiceCode: "AWSELB", ProductFamily: "Load Balancer", Location: "US East (N. Virginia)", Region: "us-east-1", UsageType: "LoadBalancerUsage", Unit: "Hrs", PricePerUnitUSD: ELBHourlyRate, Description: "$0.0225 per Application/Network Load Balancer Hour"},

	// AmazonECS
	{SKU: "ECSVCPU000000001", ServiceCode: "AmazonECS", ProductFamily: "Compute", Location: "US East (N. Virginia)", Region: "us-east-1", UsageType: "Fargate-vCPU-Hours:perCPU", Unit: "Hrs", PricePerUnitUSD: ECSTaskVCPUHourlyRate, Description: "$0.04048 per Fargate vCPU Hour"},
	{SKU: "ECSMEM0000000002", ServiceCode: "AmazonECS", ProductFamily: "Compute", Location: "US East (N. Virginia)", Region: "us-east-1", UsageType: "Fargate-GB-Hours", Unit: "Hrs", PricePerUnitUSD: ECSTaskMemGBHourRate, Description: "$0.004445 per Fargate GB Memory Hour"},

	// AmazonEKS
	{SKU: "EKSCTRL000000001", ServiceCode: "AmazonEKS", ProductFamily: "Compute", Location: "US East (N. Virginia)", Region: "us-east-1", UsageType: "AmazonEKS-Hours:perCluster", Unit: "Hrs", PricePerUnitUSD: EKSHourlyRate, Description: "$0.10 per EKS Cluster Hour"},

	// AWSLambda
	{SKU: "LAMREQ0000000001", ServiceCode: "AWSLambda", ProductFamily: "Serverless", Location: "US East (N. Virginia)", Region: "us-east-1", UsageType: "Request", Unit: "Requests", PricePerUnitUSD: 0.0000002, Description: "$0.20 per 1M Lambda requests", FreeTierEligible: true},

	// AmazonRDS
	{SKU: "RDSINST000000001", ServiceCode: "AmazonRDS", ProductFamily: "Database Instance", Location: "US East (N. Virginia)", Region: "us-east-1", InstanceType: "db.t3.medium", UsageType: "InstanceUsage:db.t3.medium", Unit: "Hrs", PricePerUnitUSD: RDSHourlyRate, Description: "$0.06 per RDS DB Instance Hour"},

	// AmazonElastiCache
	{SKU: "ECNODE0000000001", ServiceCode: "AmazonElastiCache", ProductFamily: "Cache Instance", Location: "US East (N. Virginia)", Region: "us-east-1", InstanceType: "cache.t3.small", UsageType: "NodeUsage:cache.t3.small", Unit: "Hrs", PricePerUnitUSD: ElastiCacheHourlyRate, Description: "$0.034 per ElastiCache Node Hour"},

	// AmazonRedshift
	{SKU: "RSNODE0000000001", ServiceCode: "AmazonRedshift", ProductFamily: "Compute Instance", Location: "US East (N. Virginia)", Region: "us-east-1", InstanceType: "dc2.large", UsageType: "Node:dc2.large", Unit: "Hrs", PricePerUnitUSD: RedshiftHourlyRate, Description: "$0.25 per Redshift Node Hour"},

	// AmazonS3
	{SKU: "S3STD00000000001", ServiceCode: "AmazonS3", ProductFamily: "Storage", Location: "US East (N. Virginia)", Region: "us-east-1", UsageType: "TimedStorage-ByteHrs", Unit: "GB-Mo", PricePerUnitUSD: 0.023, Description: "$0.023 per GB-month of S3 Standard storage", FreeTierEligible: true},
}

var (
	catalogEC2Rates = func() map[string]float64 {
		m := make(map[string]float64)
		for _, sku := range defaultPricingCatalog {
			if sku.ServiceCode == "AmazonEC2" && sku.InstanceType != "" {
				m[strings.ToLower(sku.InstanceType)] = sku.PricePerUnitUSD
			}
		}
		return m
	}()
	catalogEBSRates = func() map[string]float64 {
		m := make(map[string]float64)
		for _, sku := range defaultPricingCatalog {
			if sku.ServiceCode == "AmazonEC2" && sku.VolumeApiName != "" {
				m[strings.ToLower(sku.VolumeApiName)] = sku.PricePerUnitUSD
			}
		}
		return m
	}()
	freeTierInstanceTypes = func() map[string]bool {
		m := make(map[string]bool)
		for _, sku := range defaultPricingCatalog {
			if sku.ServiceCode == "AmazonEC2" && sku.InstanceType != "" && sku.FreeTierEligible {
				m[strings.ToLower(sku.InstanceType)] = true
			}
		}
		return m
	}()
)

// DefaultPricingCatalog returns a copy of the canonical pricing SKU catalog.
func DefaultPricingCatalog() []PricingSKU {
	out := make([]PricingSKU, len(defaultPricingCatalog))
	copy(out, defaultPricingCatalog)
	return out
}

// IsFreeTierEligibleInstanceType returns true for AWS Free Tier eligible EC2 instance types
// (t2.micro, t3.micro, t4g.micro).
func IsFreeTierEligibleInstanceType(instanceType string) bool {
	return freeTierInstanceTypes[strings.ToLower(strings.TrimSpace(instanceType))]
}
