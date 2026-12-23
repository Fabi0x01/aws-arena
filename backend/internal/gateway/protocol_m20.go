package gateway

import (
	"net/http"
	"strings"
)

// classifyM20REST classifies all M20 REST-JSON services.
// MUST be called after the Query/XML branch in ClassifyRequest so dual-protocol
// SES (v1 Query XML vs v2 REST-JSON under SigV4 service "ses") classifies accurately.
func classifyM20REST(svc string, r *http.Request, p *ParsedRequest) bool {
	path := strings.TrimSuffix(r.URL.EscapedPath(), "/")
	if path == "" {
		path = "/"
	}
	m := r.Method
	var op string

	switch svc {
	case "appsync":
		op = classifyAppSyncOp(m, path)
	case "es", "opensearch":
		op = classifyOpenSearchOp(m, path)
	case "pipes":
		op = classifyPipesOp(m, path)
	case "ses":
		op = classifySESv2Op(m, path)
	case "kafka":
		op = classifyKafkaOp(m, path)
	case "mq":
		op = classifyMQOp(m, path)
	case "batch":
		op = classifyBatchOp(m, path)
	case "appconfig":
		op = classifyAppConfigOp(m, path)
	case "resource-groups":
		op = classifyResourceGroupsOp(m, path)
	case "ram":
		op = classifyRAMOp(m, path)
	case "securityhub":
		op = classifySecurityHubOp(m, path)
	case "guardduty":
		op = classifyGuardDutyOp(m, path)
	case "backup":
		op = classifyBackupOp(m, path)
	case "sso-oidc":
		op = classifySSOOIDCOp(m, path)
	case "portal.sso":
		op = classifyPortalSSOOp(m, path)
	case "appconfigdata":
		op = classifyAppConfigDataOp(m, path)
	case "accessanalyzer":
		op = classifyAccessAnalyzerOp(m, path)
	default:
		return false
	}

	if op == "" {
		return false
	}
	p.Protocol = "rest-json"
	p.Operation = op
	p.Action = iamActionPrefix(svc) + ":" + op
	if len(p.ResourceARNs) == 0 {
		p.ResourceARNs = []string{"*"}
	}
	return true
}

func classifyAppSyncOp(m, path string) string {
	switch {
	case path == "/v1/apis" && m == http.MethodGet:
		return "ListGraphqlApis"
	case path == "/v1/apis" && m == http.MethodPost:
		return "CreateGraphqlApi"
	case strings.HasPrefix(path, "/v1/apis/"):
		rest := strings.TrimPrefix(path, "/v1/apis/")
		parts := strings.Split(rest, "/")
		if len(parts) == 1 {
			switch m {
			case http.MethodGet:
				return "GetGraphqlApi"
			case http.MethodPost:
				return "UpdateGraphqlApi"
			case http.MethodDelete:
				return "DeleteGraphqlApi"
			}
		}
		if len(parts) == 2 && parts[1] == "apikeys" {
			if m == http.MethodGet {
				return "ListApiKeys"
			}
			if m == http.MethodPost {
				return "CreateApiKey"
			}
		}
		if len(parts) == 3 && parts[1] == "apikeys" && m == http.MethodDelete {
			return "DeleteApiKey"
		}
		if len(parts) == 2 && parts[1] == "schemacreation" && m == http.MethodPost {
			return "StartSchemaCreation"
		}
		if len(parts) == 2 && parts[1] == "schemacreation" && m == http.MethodGet {
			return "GetSchemaCreationStatus"
		}
		if len(parts) == 2 && parts[1] == "schema" && m == http.MethodGet {
			return "GetIntrospectionSchema"
		}
		if len(parts) == 2 && parts[1] == "datasources" {
			if m == http.MethodGet {
				return "ListDataSources"
			}
			if m == http.MethodPost {
				return "CreateDataSource"
			}
		}
		if len(parts) == 3 && parts[1] == "datasources" {
			switch m {
			case http.MethodGet:
				return "GetDataSource"
			case http.MethodPost:
				return "UpdateDataSource"
			case http.MethodDelete:
				return "DeleteDataSource"
			}
		}
		if len(parts) == 4 && parts[1] == "types" && parts[3] == "resolvers" {
			if m == http.MethodGet {
				return "ListResolvers"
			}
			if m == http.MethodPost {
				return "CreateResolver"
			}
		}
		if len(parts) == 5 && parts[1] == "types" && parts[3] == "resolvers" {
			switch m {
			case http.MethodGet:
				return "GetResolver"
			case http.MethodPost:
				return "UpdateResolver"
			case http.MethodDelete:
				return "DeleteResolver"
			}
		}
	}
	return ""
}

func classifyOpenSearchOp(m, path string) string {
	switch {
	case (path == "/2021-01-01/opensearch/domain" || path == "/2015-01-01/es/domain") && m == http.MethodPost:
		return "CreateDomain"
	case (path == "/2021-01-01/domain" || path == "/2015-01-01/domain") && m == http.MethodGet:
		return "ListDomainNames"
	case strings.HasPrefix(path, "/2021-01-01/opensearch/domain/") || strings.HasPrefix(path, "/2015-01-01/es/domain/"):
		if strings.HasSuffix(path, "/config") && m == http.MethodPost {
			return "UpdateDomainConfig"
		}
		switch m {
		case http.MethodGet:
			return "DescribeDomain"
		case http.MethodDelete:
			return "DeleteDomain"
		}
	}
	return ""
}

func classifyPipesOp(m, path string) string {
	switch {
	case path == "/v1/pipes" && m == http.MethodGet:
		return "ListPipes"
	case strings.HasPrefix(path, "/tags/"):
		switch m {
		case http.MethodGet:
			return "ListTagsForResource"
		case http.MethodPost:
			return "TagResource"
		case http.MethodDelete:
			return "UntagResource"
		}
	case strings.HasPrefix(path, "/v1/pipes/"):
		rest := strings.TrimPrefix(path, "/v1/pipes/")
		parts := strings.Split(rest, "/")
		if len(parts) == 1 {
			switch m {
			case http.MethodPost:
				return "CreatePipe"
			case http.MethodGet:
				return "DescribePipe"
			case http.MethodPut:
				return "UpdatePipe"
			case http.MethodDelete:
				return "DeletePipe"
			}
		}
		if len(parts) == 2 && m == http.MethodPost {
			switch parts[1] {
			case "start":
				return "StartPipe"
			case "stop":
				return "StopPipe"
			}
		}
	}
	return ""
}

func classifySESv2Op(m, path string) string {
	switch {
	case path == "/v2/email/identities" && m == http.MethodPost:
		return "CreateEmailIdentity"
	case path == "/v2/email/identities" && m == http.MethodGet:
		return "ListEmailIdentities"
	case strings.HasPrefix(path, "/v2/email/identities/"):
		rest := strings.TrimPrefix(path, "/v2/email/identities/")
		if !strings.Contains(rest, "/") {
			switch m {
			case http.MethodGet:
				return "GetEmailIdentity"
			case http.MethodDelete:
				return "DeleteEmailIdentity"
			}
		}
	case path == "/v2/email/outbound-emails" && m == http.MethodPost:
		return "SendEmail"
	case path == "/v2/email/configuration-sets" && m == http.MethodPost:
		return "CreateConfigurationSet"
	case path == "/v2/email/configuration-sets" && m == http.MethodGet:
		return "ListConfigurationSets"
	case strings.HasPrefix(path, "/v2/email/configuration-sets/"):
		rest := strings.TrimPrefix(path, "/v2/email/configuration-sets/")
		if !strings.Contains(rest, "/") {
			switch m {
			case http.MethodGet:
				return "GetConfigurationSet"
			case http.MethodDelete:
				return "DeleteConfigurationSet"
			}
		}
	case path == "/v2/email/account" && m == http.MethodGet:
		return "GetAccount"
	}
	return ""
}

func classifyKafkaOp(m, path string) string {
	switch {
	case path == "/api/v2/clusters" && m == http.MethodGet:
		return "ListClustersV2"
	case path == "/api/v2/clusters" && m == http.MethodPost:
		return "CreateClusterV2"
	case strings.HasPrefix(path, "/api/v2/clusters/") && m == http.MethodGet:
		return "DescribeClusterV2"
	case path == "/v1/clusters" && m == http.MethodGet:
		return "ListClusters"
	case path == "/v1/clusters" && m == http.MethodPost:
		return "CreateCluster"
	case strings.HasPrefix(path, "/v1/clusters/"):
		rest := strings.TrimPrefix(path, "/v1/clusters/")
		parts := strings.Split(rest, "/")
		if len(parts) == 1 {
			switch m {
			case http.MethodGet:
				return "DescribeCluster"
			case http.MethodDelete:
				return "DeleteCluster"
			}
		}
		if len(parts) == 2 && parts[1] == "bootstrap-brokers" && m == http.MethodGet {
			return "GetBootstrapBrokers"
		}
	case path == "/v1/configurations" && m == http.MethodGet:
		return "ListConfigurations"
	case path == "/v1/configurations" && m == http.MethodPost:
		return "CreateConfiguration"
	case strings.HasPrefix(path, "/v1/configurations/"):
		switch m {
		case http.MethodGet:
			return "DescribeConfiguration"
		case http.MethodDelete:
			return "DeleteConfiguration"
		}
	}
	return ""
}

func classifyMQOp(m, path string) string {
	switch {
	case path == "/v1/brokers" && m == http.MethodGet:
		return "ListBrokers"
	case path == "/v1/brokers" && m == http.MethodPost:
		return "CreateBroker"
	case strings.HasPrefix(path, "/v1/brokers/"):
		rest := strings.TrimPrefix(path, "/v1/brokers/")
		parts := strings.Split(rest, "/")
		if len(parts) == 1 {
			switch m {
			case http.MethodGet:
				return "DescribeBroker"
			case http.MethodPut:
				return "UpdateBroker"
			case http.MethodDelete:
				return "DeleteBroker"
			}
		}
		if len(parts) == 2 && parts[1] == "reboot" && m == http.MethodPost {
			return "RebootBroker"
		}
	case path == "/v1/configurations" && m == http.MethodGet:
		return "ListConfigurations"
	case path == "/v1/configurations" && m == http.MethodPost:
		return "CreateConfiguration"
	case strings.HasPrefix(path, "/v1/configurations/"):
		switch m {
		case http.MethodGet:
			return "DescribeConfiguration"
		case http.MethodPut:
			return "UpdateConfiguration"
		}
	}
	return ""
}

func classifyBatchOp(m, path string) string {
	if m != http.MethodPost {
		return ""
	}
	switch path {
	case "/v1/createcomputeenvironment":
		return "CreateComputeEnvironment"
	case "/v1/describecomputeenvironments":
		return "DescribeComputeEnvironments"
	case "/v1/updatecomputeenvironment":
		return "UpdateComputeEnvironment"
	case "/v1/deletecomputeenvironment":
		return "DeleteComputeEnvironment"
	case "/v1/createjobqueue":
		return "CreateJobQueue"
	case "/v1/describejobqueues":
		return "DescribeJobQueues"
	case "/v1/updatejobqueue":
		return "UpdateJobQueue"
	case "/v1/deletejobqueue":
		return "DeleteJobQueue"
	case "/v1/registerjobdefinition":
		return "RegisterJobDefinition"
	case "/v1/describejobdefinitions":
		return "DescribeJobDefinitions"
	case "/v1/deregisterjobdefinition":
		return "DeregisterJobDefinition"
	case "/v1/submitjob":
		return "SubmitJob"
	case "/v1/describejobs":
		return "DescribeJobs"
	case "/v1/listjobs":
		return "ListJobs"
	case "/v1/terminatejob":
		return "TerminateJob"
	case "/v1/canceljob":
		return "CancelJob"
	}
	return ""
}

func classifyAppConfigOp(m, path string) string {
	switch {
	case path == "/applications" && m == http.MethodGet:
		return "ListApplications"
	case path == "/applications" && m == http.MethodPost:
		return "CreateApplication"
	case strings.HasPrefix(path, "/applications/"):
		rest := strings.TrimPrefix(path, "/applications/")
		parts := strings.Split(rest, "/")
		if len(parts) == 1 {
			switch m {
			case http.MethodGet:
				return "GetApplication"
			case http.MethodPatch:
				return "UpdateApplication"
			case http.MethodDelete:
				return "DeleteApplication"
			}
		}
		if len(parts) == 2 && parts[1] == "environments" {
			if m == http.MethodGet {
				return "ListEnvironments"
			}
			if m == http.MethodPost {
				return "CreateEnvironment"
			}
		}
		if len(parts) == 3 && parts[1] == "environments" {
			switch m {
			case http.MethodGet:
				return "GetEnvironment"
			case http.MethodPatch:
				return "UpdateEnvironment"
			case http.MethodDelete:
				return "DeleteEnvironment"
			}
		}
		if len(parts) == 4 && parts[1] == "environments" && parts[3] == "deployments" {
			if m == http.MethodGet {
				return "ListDeployments"
			}
			if m == http.MethodPost {
				return "StartDeployment"
			}
		}
		if len(parts) == 5 && parts[1] == "environments" && parts[3] == "deployments" {
			if m == http.MethodGet {
				return "GetDeployment"
			}
			if m == http.MethodDelete {
				return "StopDeployment"
			}
		}
		if len(parts) == 2 && parts[1] == "configurationprofiles" {
			if m == http.MethodGet {
				return "ListConfigurationProfiles"
			}
			if m == http.MethodPost {
				return "CreateConfigurationProfile"
			}
		}
		if len(parts) == 3 && parts[1] == "configurationprofiles" {
			switch m {
			case http.MethodGet:
				return "GetConfigurationProfile"
			case http.MethodPatch:
				return "UpdateConfigurationProfile"
			case http.MethodDelete:
				return "DeleteConfigurationProfile"
			}
		}
		if len(parts) == 4 && parts[1] == "configurationprofiles" && parts[3] == "hostedconfigurationversions" {
			if m == http.MethodGet {
				return "ListHostedConfigurationVersions"
			}
			if m == http.MethodPost {
				return "CreateHostedConfigurationVersion"
			}
		}
		if len(parts) == 5 && parts[1] == "configurationprofiles" && parts[3] == "hostedconfigurationversions" {
			if m == http.MethodGet {
				return "GetHostedConfigurationVersion"
			}
			if m == http.MethodDelete {
				return "DeleteHostedConfigurationVersion"
			}
		}
	case path == "/deploymentstrategies" && m == http.MethodGet:
		return "ListDeploymentStrategies"
	case path == "/deploymentstrategies" && m == http.MethodPost:
		return "CreateDeploymentStrategy"
	case strings.HasPrefix(path, "/deploymentstrategies/"):
		switch m {
		case http.MethodGet:
			return "GetDeploymentStrategy"
		case http.MethodPatch:
			return "UpdateDeploymentStrategy"
		case http.MethodDelete:
			return "DeleteDeploymentStrategy"
		}
	}
	return ""
}

func classifyResourceGroupsOp(m, path string) string {
	switch {
	case path == "/groups" && m == http.MethodPost:
		return "CreateGroup"
	case path == "/groups-list" && m == http.MethodPost:
		return "ListGroups"
	case path == "/get-group" && m == http.MethodPost:
		return "GetGroup"
	case path == "/get-group-query" && m == http.MethodPost:
		return "GetGroupQuery"
	case path == "/update-group-query" && m == http.MethodPost:
		return "UpdateGroupQuery"
	case path == "/update-group" && m == http.MethodPost:
		return "UpdateGroup"
	case path == "/delete-group" && m == http.MethodPost:
		return "DeleteGroup"
	case path == "/list-group-resources" && m == http.MethodPost:
		return "ListGroupResources"
	case path == "/group-resources" && m == http.MethodPost:
		return "GroupResources"
	case path == "/ungroup-resources" && m == http.MethodPost:
		return "UngroupResources"
	case path == "/put-group-configuration" && m == http.MethodPost:
		return "PutGroupConfiguration"
	case path == "/get-group-configuration" && m == http.MethodPost:
		return "GetGroupConfiguration"
	case path == "/resources/search" && m == http.MethodPost:
		return "SearchResources"
	case strings.HasPrefix(path, "/resources/") && strings.HasSuffix(path, "/tags"):
		switch m {
		case http.MethodGet:
			return "GetTags"
		case http.MethodPut:
			return "Tag"
		case http.MethodPatch:
			return "Untag"
		}
	}
	return ""
}

func classifyRAMOp(m, path string) string {
	switch {
	case path == "/createresourceshare" && m == http.MethodPost:
		return "CreateResourceShare"
	case path == "/getresourceshares" && m == http.MethodPost:
		return "GetResourceShares"
	case path == "/updateresourceshare" && m == http.MethodPost:
		return "UpdateResourceShare"
	case path == "/deleteresourceshare" && m == http.MethodDelete:
		return "DeleteResourceShare"
	case path == "/associateresourceshare" && m == http.MethodPost:
		return "AssociateResourceShare"
	case path == "/disassociateresourceshare" && m == http.MethodPost:
		return "DisassociateResourceShare"
	case path == "/listresources" && m == http.MethodPost:
		return "ListResources"
	case path == "/listprincipals" && m == http.MethodPost:
		return "ListPrincipals"
	case path == "/getresourceshareassociations" && m == http.MethodPost:
		return "GetResourceShareAssociations"
	case path == "/enablesharingwithawsorganization" && m == http.MethodPost:
		return "EnableSharingWithAwsOrganization"
	case path == "/getresourceshareinvitations" && m == http.MethodPost:
		return "GetResourceShareInvitations"
	case path == "/acceptresourceshareinvitation" && m == http.MethodPost:
		return "AcceptResourceShareInvitation"
	case path == "/rejectresourceshareinvitation" && m == http.MethodPost:
		return "RejectResourceShareInvitation"
	case path == "/getresourcepolicies" && m == http.MethodPost:
		return "GetResourcePolicies"
	}
	return ""
}

func classifySecurityHubOp(m, path string) string {
	switch {
	case path == "/accounts" && m == http.MethodPost:
		return "EnableSecurityHub"
	case path == "/accounts" && m == http.MethodDelete:
		return "DisableSecurityHub"
	case path == "/accounts" && m == http.MethodGet:
		return "DescribeHub"
	case path == "/standards/register" && m == http.MethodPost:
		return "BatchEnableStandards"
	case path == "/standards/deregister" && m == http.MethodPost:
		return "BatchDisableStandards"
	case path == "/standards/get" && m == http.MethodPost:
		return "GetEnabledStandards"
	case path == "/standards" && m == http.MethodGet:
		return "DescribeStandards"
	case path == "/standards/subscriptions" && m == http.MethodGet:
		return "GetEnabledStandards"
	case strings.HasPrefix(path, "/standards/controls/") && (m == http.MethodPost || m == http.MethodGet):
		return "DescribeStandardsControls"
	case strings.HasPrefix(path, "/standards/control/") && m == http.MethodPatch:
		return "UpdateStandardsControl"
	case path == "/findings" && m == http.MethodPost:
		return "GetFindings"
	case path == "/findings/batchupdate" && m == http.MethodPatch:
		return "BatchUpdateFindings"
	case path == "/findings/import" && m == http.MethodPost:
		return "BatchImportFindings"
	case path == "/insights/get" && m == http.MethodPost:
		return "GetInsights"
	case path == "/insights" && m == http.MethodPost:
		return "CreateInsight"
	case strings.HasPrefix(path, "/insights/results/") && m == http.MethodGet:
		return "GetInsightResults"
	case strings.HasPrefix(path, "/insights/") && m == http.MethodDelete:
		return "DeleteInsight"
	case path == "/actionTargets" && m == http.MethodPost:
		return "CreateActionTarget"
	case path == "/actionTargets/get" && m == http.MethodPost:
		return "DescribeActionTargets"
	case strings.HasPrefix(path, "/actionTargets/") && m == http.MethodDelete:
		return "DeleteActionTarget"
	}
	return ""
}

func classifyGuardDutyOp(m, path string) string {
	switch {
	case path == "/detector" && m == http.MethodPost:
		return "CreateDetector"
	case path == "/detector" && m == http.MethodGet:
		return "ListDetectors"
	case strings.HasPrefix(path, "/detector/"):
		rest := strings.TrimPrefix(path, "/detector/")
		parts := strings.Split(rest, "/")
		if len(parts) == 1 {
			switch m {
			case http.MethodGet:
				return "GetDetector"
			case http.MethodDelete:
				return "DeleteDetector"
			}
		}
		if len(parts) == 2 && parts[1] == "findings" && m == http.MethodPost {
			return "ListFindings"
		}
		if len(parts) == 3 && parts[1] == "findings" && m == http.MethodPost {
			switch parts[2] {
			case "create":
				return "CreateSampleFindings"
			case "get":
				return "GetFindings"
			case "archive":
				return "ArchiveFindings"
			}
		}
	}
	return ""
}

func classifyBackupOp(m, path string) string {
	switch {
	case path == "/backup-vaults" && m == http.MethodGet:
		return "ListBackupVaults"
	case strings.HasPrefix(path, "/backup-vaults/"):
		rest := strings.TrimPrefix(path, "/backup-vaults/")
		parts := strings.Split(rest, "/")
		if len(parts) == 1 {
			switch m {
			case http.MethodPut:
				return "CreateBackupVault"
			case http.MethodGet:
				return "DescribeBackupVault"
			case http.MethodDelete:
				return "DeleteBackupVault"
			}
		}
		if len(parts) == 2 && parts[1] == "recovery-points" && m == http.MethodGet {
			return "ListRecoveryPointsByBackupVault"
		}
		if len(parts) == 3 && parts[1] == "recovery-points" {
			switch m {
			case http.MethodGet:
				return "DescribeRecoveryPoint"
			case http.MethodDelete:
				return "DeleteRecoveryPoint"
			}
		}
	case path == "/backup/plans" && m == http.MethodPut:
		return "CreateBackupPlan"
	case path == "/backup/plans" && m == http.MethodGet:
		return "ListBackupPlans"
	case strings.HasPrefix(path, "/backup/plans/"):
		rest := strings.TrimPrefix(path, "/backup/plans/")
		parts := strings.Split(rest, "/")
		if len(parts) == 1 {
			switch m {
			case http.MethodGet:
				return "GetBackupPlan"
			case http.MethodDelete:
				return "DeleteBackupPlan"
			}
		}
		if len(parts) == 2 && parts[1] == "selections" {
			switch m {
			case http.MethodPut:
				return "CreateBackupSelection"
			case http.MethodGet:
				return "ListBackupSelections"
			}
		}
		if len(parts) == 3 && parts[1] == "selections" && m == http.MethodDelete {
			return "DeleteBackupSelection"
		}
	case path == "/backup-jobs" && m == http.MethodPut:
		return "StartBackupJob"
	case path == "/backup-jobs" && m == http.MethodGet:
		return "ListBackupJobs"
	case strings.HasPrefix(path, "/backup-jobs/") && m == http.MethodGet:
		return "DescribeBackupJob"
	case path == "/restore-jobs" && m == http.MethodPut:
		return "StartRestoreJob"
	case path == "/restore-jobs" && m == http.MethodGet:
		return "ListRestoreJobs"
	case strings.HasPrefix(path, "/restore-jobs/") && m == http.MethodGet:
		return "DescribeRestoreJob"
	}
	return ""
}

func classifySSOOIDCOp(m, path string) string {
	if m != http.MethodPost {
		return ""
	}
	switch path {
	case "/client/register":
		return "RegisterClient"
	case "/device_authorization":
		return "StartDeviceAuthorization"
	case "/token":
		return "CreateToken"
	}
	return ""
}

func classifyPortalSSOOp(m, path string) string {
	switch {
	case path == "/assignment/accounts" && m == http.MethodGet:
		return "ListAccounts"
	case path == "/assignment/roles" && m == http.MethodGet:
		return "ListAccountRoles"
	case path == "/federation/credentials" && m == http.MethodGet:
		return "GetRoleCredentials"
	case path == "/logout" && m == http.MethodPost:
		return "Logout"
	}
	return ""
}

func classifyAppConfigDataOp(m, path string) string {
	switch {
	case path == "/configurationsessions" && m == http.MethodPost:
		return "StartConfigurationSession"
	case path == "/configuration" && m == http.MethodGet:
		return "GetLatestConfiguration"
	}
	return ""
}

func classifyAccessAnalyzerOp(m, path string) string {
	switch {
	case path == "/analyzer" && m == http.MethodPut:
		return "CreateAnalyzer"
	case path == "/analyzer" && m == http.MethodGet:
		return "ListAnalyzers"
	case strings.HasPrefix(path, "/analyzer/"):
		switch m {
		case http.MethodGet:
			return "GetAnalyzer"
		case http.MethodDelete:
			return "DeleteAnalyzer"
		}
	case path == "/policy/validation" && m == http.MethodPost:
		return "ValidatePolicy"
	case path == "/finding" && m == http.MethodPost:
		return "ListFindings"
	case path == "/finding" && m == http.MethodPut:
		return "UpdateFindings"
	case strings.HasPrefix(path, "/finding/") && m == http.MethodGet:
		return "GetFinding"
	case path == "/resource/scan" && m == http.MethodPost:
		return "StartResourceScan"
	}
	return ""
}
