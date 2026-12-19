import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Spinner from "@cloudscape-design/components/spinner";
import Box from "@cloudscape-design/components/box";
import { fetchCapabilities, fetchSession, SessionExpiredError } from "./api";
import { ConsoleProvider, useConsole } from "./context/ConsoleContext";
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
import { EdgePage } from "./pages/EdgePage";
import { IntegrationDataPage } from "./pages/IntegrationDataPage";
import { OpsSecurityPage } from "./pages/OpsSecurityPage";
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
  const { route } = useConsole();
  const [shellTarget, setShellTarget] = useState<{ path: string; title: string } | null>(null);

  let body = <HomePage session={session} />;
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
    case "cognito":
    case "cloudfront":
      body = <EdgePage manifest={manifest} />;
      break;
    case "dynamodb":
    case "sqs":
    case "sns":
    case "eventbridge":
    case "stepfunctions":
    case "kinesis":
    case "rds":
    case "elasticache":
      body = <IntegrationDataPage manifest={manifest} />;
      break;
    case "secretsmanager":
    case "ssm":
    case "cloudwatch":
    case "cloudtrail":
      body = <OpsSecurityPage manifest={manifest} onOpenShell={setShellTarget} />;
      break;
    default:
      body = <HomePage session={session} />;
  }

  return (
    <ConsoleShell
      session={session}
      manifest={manifest}
      onRoleChanged={onRoleChanged}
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

  const sessQ = useQuery({ queryKey: ["session"], queryFn: fetchSession, retry: false });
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
    <ConsoleProvider regions={sessQ.data.regions}>
      <ConsoleRouter
        session={sessQ.data}
        manifest={capQ.data}
        onRoleChanged={() => qc.invalidateQueries()}
      />
    </ConsoleProvider>
  );
}
