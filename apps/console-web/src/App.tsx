import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Spinner from "@cloudscape-design/components/spinner";
import Box from "@cloudscape-design/components/box";
import { fetchCapabilities, fetchSession, SessionExpiredError } from "./api";
import { ConsoleProvider, useConsole } from "./context/ConsoleContext";
import { ConsoleEventsProvider } from "./hooks/useConsoleEvents";
import { ConsoleShell } from "./components/ConsoleShell";
import { SessionExpired } from "./components/SessionExpired";
import { HomePage } from "./pages/HomePage";
import { IAMPage } from "./pages/IAMPage";
import { VPCPage } from "./pages/VPCPage";
import { EC2Page } from "./pages/EC2Page";
import { S3Page } from "./pages/S3Page";
import { KMSPage } from "./pages/KMSPage";
import { OrganizationsPage } from "./pages/OrganizationsPage";
import { ControlTowerPage } from "./pages/ControlTowerPage";
import { LambdaPage } from "./pages/LambdaPage";
import { LoadBalancersPage } from "./pages/LoadBalancersPage";
import { APIGatewayPage } from "./pages/APIGatewayPage";
import { CognitoPage } from "./pages/CognitoPage";
import { CloudFrontPage } from "./pages/CloudFrontPage";
import { DynamoDBPage } from "./pages/DynamoDBPage";
import { SQSPage } from "./pages/SQSPage";
import { SNSPage } from "./pages/SNSPage";
import { EventBridgePage } from "./pages/EventBridgePage";
import { StepFunctionsPage } from "./pages/StepFunctionsPage";
import { KinesisPage } from "./pages/KinesisPage";
import { RDSPage } from "./pages/RDSPage";
import { ElastiCachePage } from "./pages/ElastiCachePage";
import { SecretsManagerPage } from "./pages/SecretsManagerPage";
import { SSMPage } from "./pages/SSMPage";
import { CloudWatchPage } from "./pages/CloudWatchPage";
import { CloudTrailPage } from "./pages/CloudTrailPage";
import { ConfigPage } from "./pages/ConfigPage";
import { GuardDutyPage } from "./pages/GuardDutyPage";
import { XRayPage } from "./pages/XRayPage";
import { ECRPage } from "./pages/ECRPage";
import { ECSPage } from "./pages/ECSPage";
import { EKSPage } from "./pages/EKSPage";
import { Route53Page } from "./pages/Route53Page";
import { ACMPage } from "./pages/ACMPage";
import { WAFv2Page } from "./pages/WAFv2Page";
import { AutoScalingPage } from "./pages/AutoScalingPage";
import { TransitGatewayPage } from "./pages/TransitGatewayPage";
import { GluePage } from "./pages/GluePage";
import { AthenaPage } from "./pages/AthenaPage";
import { OpenSearchPage } from "./pages/OpenSearchPage";
import { CodeCommitPage } from "./pages/CodeCommitPage";
import { CodeBuildPage } from "./pages/CodeBuildPage";
import { CodePipelinePage } from "./pages/CodePipelinePage";
import { BackupPage } from "./pages/BackupPage";
import { EFSPage } from "./pages/EFSPage";
import { CloudFormationPage } from "./pages/CloudFormationPage";
import { AppSyncPage } from "./pages/AppSyncPage";
import { SESPage } from "./pages/SESPage";
import { MSKPage } from "./pages/MSKPage";
import { MQPage } from "./pages/MQPage";
import { CodeDeployPage } from "./pages/CodeDeployPage";
import { BatchPage } from "./pages/BatchPage";
import { RedshiftPage } from "./pages/RedshiftPage";
import { AppConfigPage } from "./pages/AppConfigPage";
import { IAMIdentityCenterPage } from "./pages/IAMIdentityCenterPage";
import { BillingPage } from "./pages/BillingPage";
import { ResourceGroupsPage } from "./pages/ResourceGroupsPage";
import { RAMPage } from "./pages/RAMPage";
import { SecurityHubPage } from "./pages/SecurityHubPage";
import { CloudMapPage } from "./pages/CloudMapPage";
import { AccessAnalyzerPage } from "./pages/AccessAnalyzerPage";
import { NetworkFirewallPage } from "./pages/NetworkFirewallPage";
import { ACMPCAPage } from "./pages/ACMPCAPage";
import { DMSPage } from "./pages/DMSPage";
import { BedrockPage } from "./pages/BedrockPage";
import { IoTCorePage } from "./pages/IoTCorePage";
import { CodeArtifactPage } from "./pages/CodeArtifactPage";
import { VerifiedPermissionsPage } from "./pages/VerifiedPermissionsPage";
import { LakeFormationPage } from "./pages/LakeFormationPage";
import { GlobalAcceleratorPage } from "./pages/GlobalAcceleratorPage";
import { DataSyncPage } from "./pages/DataSyncPage";
import { TransferFamilyPage } from "./pages/TransferFamilyPage";
import { ServiceCatalogPage } from "./pages/ServiceCatalogPage";
import { ElasticBeanstalkPage } from "./pages/ElasticBeanstalkPage";
import { CloudHSMPage } from "./pages/CloudHSMPage";
import { DocumentDBPage } from "./pages/DocumentDBPage";
import { MemoryDBPage } from "./pages/MemoryDBPage";
import { ApplicationAutoScalingPage } from "./pages/ApplicationAutoScalingPage";
import { NeptunePage } from "./pages/NeptunePage";
import { SWFPage } from "./pages/SWFPage";
import { FlinkPage } from "./pages/FlinkPage";
import { AccountManagementPage } from "./pages/AccountManagementPage";
import { UnifiedSettingsPage } from "./pages/UnifiedSettingsPage";
import { AccessPortalPage } from "./pages/AccessPortalPage";
import type { CapabilityManifest } from "./capabilities";
import type { SessionInfo } from "./api";

function ConsoleRouter({
  session,
  manifest,
  onRoleChanged,
}: {
  session: SessionInfo;
  manifest: CapabilityManifest;
  onRoleChanged: () => void;
}) {
  const { route, clearSplitPanel } = useConsole();
  const [shellTarget, setShellTarget] = useState<{ path: string; title: string } | null>(null);

  const rawHash = typeof window !== "undefined" ? window.location.hash : "";
  const isEmptyHash = rawHash === "" || rawHash === "#";
  if (route.service === "portal" || (isEmptyHash && session.access_portal === true)) {
    return (
      <AccessPortalPage
        session={session}
        onRoleChanged={() => {
          clearSplitPanel();
          return onRoleChanged();
        }}
      />
    );
  }

  let body = <HomePage session={session} manifest={manifest} />;
  switch (route.service) {
    case "iam":
      body = <IAMPage />;
      break;
    case "vpc":
      body = <VPCPage />;
      break;
    case "ec2":
      body = (
        <EC2Page
          manifest={manifest}
          onConnect={(id) =>
            setShellTarget({ path: `/ws/terminal/ec2/${id}`, title: `EC2 Instance Connect: ${id}` })
          }
        />
      );
      break;
    case "s3":
      body = <S3Page />;
      break;
    case "kms":
      body = <KMSPage />;
      break;
    case "organizations":
      body = <OrganizationsPage />;
      break;
    case "controltower":
      body = <ControlTowerPage />;
      break;
    case "lambda":
      body = <LambdaPage manifest={manifest} />;
      break;
    case "elbv2":
      body = <LoadBalancersPage manifest={manifest} />;
      break;
    case "apigateway":
      body = <APIGatewayPage />;
      break;
    case "cognito":
      body = <CognitoPage />;
      break;
    case "cloudfront":
      body = <CloudFrontPage />;
      break;
    case "dynamodb":
      body = <DynamoDBPage />;
      break;
    case "sqs":
      body = <SQSPage />;
      break;
    case "sns":
      body = <SNSPage />;
      break;
    case "eventbridge":
      body = <EventBridgePage />;
      break;
    case "stepfunctions":
      body = <StepFunctionsPage />;
      break;
    case "kinesis":
      body = <KinesisPage />;
      break;
    case "rds":
      body = <RDSPage />;
      break;
    case "elasticache":
      body = <ElastiCachePage />;
      break;
    case "secretsmanager":
      body = <SecretsManagerPage />;
      break;
    case "ssm":
      body = <SSMPage onOpenShell={setShellTarget} />;
      break;
    case "cloudwatch":
      body = <CloudWatchPage />;
      break;
    case "cloudtrail":
      body = <CloudTrailPage />;
      break;
    case "config":
      body = <ConfigPage />;
      break;
    case "guardduty":
      body = <GuardDutyPage />;
      break;
    case "xray":
      body = <XRayPage />;
      break;
    case "ecr":
      body = <ECRPage />;
      break;
    case "ecs":
      body = <ECSPage onOpenShell={setShellTarget} />;
      break;
    case "eks":
      body = <EKSPage />;
      break;
    case "route53":
      body = <Route53Page />;
      break;
    case "acm":
      body = <ACMPage />;
      break;
    case "wafv2":
      body = <WAFv2Page />;
      break;
    case "autoscaling":
      body = <AutoScalingPage />;
      break;
    case "transitgateway":
      body = <TransitGatewayPage />;
      break;
    case "glue":
      body = <GluePage />;
      break;
    case "athena":
      body = <AthenaPage />;
      break;
    case "opensearch":
      body = <OpenSearchPage />;
      break;
    case "codecommit":
      body = <CodeCommitPage />;
      break;
    case "codebuild":
      body = <CodeBuildPage />;
      break;
    case "codepipeline":
      body = <CodePipelinePage />;
      break;
    case "backup":
      body = <BackupPage />;
      break;
    case "efs":
      body = <EFSPage />;
      break;
    case "cloudformation":
      body = <CloudFormationPage />;
      break;
    case "appsync":
      body = <AppSyncPage />;
      break;
    case "ses":
      body = <SESPage />;
      break;
    case "msk":
      body = <MSKPage />;
      break;
    case "mq":
      body = <MQPage />;
      break;
    case "codedeploy":
      body = <CodeDeployPage />;
      break;
    case "batch":
      body = <BatchPage />;
      break;
    case "redshift":
      body = <RedshiftPage />;
      break;
    case "appconfig":
      body = <AppConfigPage />;
      break;
    case "sso":
      body = <IAMIdentityCenterPage />;
      break;
    case "billing":
      body = <BillingPage />;
      break;
    case "resource-groups":
      body = <ResourceGroupsPage />;
      break;
    case "ram":
      body = <RAMPage />;
      break;
    case "securityhub":
      body = <SecurityHubPage />;
      break;
    case "cloudmap":
      body = <CloudMapPage />;
      break;
    case "accessanalyzer":
      body = <AccessAnalyzerPage />;
      break;
    case "networkfirewall":
      body = <NetworkFirewallPage />;
      break;
    case "acmpca":
      body = <ACMPCAPage />;
      break;
    case "dms":
      body = <DMSPage />;
      break;
    case "bedrock":
      body = <BedrockPage />;
      break;
    case "iot":
      body = <IoTCorePage />;
      break;
    case "codeartifact":
      body = <CodeArtifactPage />;
      break;
    case "verifiedpermissions":
      body = <VerifiedPermissionsPage />;
      break;
    case "lakeformation":
      body = <LakeFormationPage />;
      break;
    case "globalaccelerator":
      body = <GlobalAcceleratorPage />;
      break;
    case "datasync":
      body = <DataSyncPage />;
      break;
    case "transfer":
      body = <TransferFamilyPage />;
      break;
    case "servicecatalog":
      body = <ServiceCatalogPage />;
      break;
    case "elasticbeanstalk":
      body = <ElasticBeanstalkPage />;
      break;
    case "cloudhsmv2":
      body = <CloudHSMPage />;
      break;
    case "docdb":
      body = <DocumentDBPage />;
      break;
    case "memorydb":
      body = <MemoryDBPage />;
      break;
    case "application-autoscaling":
      body = <ApplicationAutoScalingPage />;
      break;
    case "neptune":
      body = <NeptunePage />;
      break;
    case "swf":
      body = <SWFPage />;
      break;
    case "kinesisanalyticsv2":
      body = <FlinkPage />;
      break;
    case "account":
      body = <AccountManagementPage />;
      break;
    case "settings":
      body = <UnifiedSettingsPage accountId={session.account_id} />;
      break;
    default:
      body = <HomePage session={session} manifest={manifest} />;
  }

  return (
    <ConsoleShell
      session={session}
      manifest={manifest}
      onRoleChanged={() => {
        clearSplitPanel();
        onRoleChanged();
      }}
      shellTarget={shellTarget}
      onOpenShell={setShellTarget}
    >
      {body}
    </ConsoleShell>
  );
}

export default function App() {
  const [expired, setExpired] = useState(false);
  const qc = useQueryClient();

  useEffect(() => {
    return qc.getQueryCache().subscribe((event) => {
      if (event.type === "updated" && event.query.state.error instanceof SessionExpiredError) {
        setExpired(true);
      }
    });
  }, [qc]);

  const sessQ = useQuery({ queryKey: ["session"], queryFn: () => fetchSession(), retry: false });
  const capQ = useQuery({ queryKey: ["capabilities"], queryFn: fetchCapabilities, retry: false });

  if (expired || sessQ.error instanceof SessionExpiredError || capQ.error instanceof SessionExpiredError) {
    return <SessionExpired />;
  }
  if (sessQ.isLoading || capQ.isLoading || !sessQ.data || !capQ.data) {
    return (
      <Box padding="xxl" textAlign="center">
        <Spinner size="large" />
      </Box>
    );
  }

  return (
    <ConsoleProvider key={sessQ.data.session_id} regions={sessQ.data.regions}>
      <ConsoleEventsProvider session={sessQ.data} onSessionExpired={() => setExpired(true)}>
        <ConsoleRouter
          session={sessQ.data}
          manifest={capQ.data}
          onRoleChanged={() => qc.invalidateQueries()}
        />
      </ConsoleEventsProvider>
    </ConsoleProvider>
  );
}
