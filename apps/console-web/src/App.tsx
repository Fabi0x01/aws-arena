import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Spinner from "@cloudscape-design/components/spinner";
import Box from "@cloudscape-design/components/box";
import { fetchCapabilities, fetchSession, SessionExpiredError } from "./api";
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

export default function App() {
  const [page, setPage] = useState("home");
  const [shellTarget, setShellTarget] = useState<{ path: string; title: string } | null>(null);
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

  let body = <HomePage onNavigate={setPage} />;
  if (page === "iam") body = <IAMPage />;
  if (page === "vpc") body = <VPCPage />;
  if (page === "ec2") body = <EC2Page onConnect={(id) => setShellTarget({ path: `/ws/terminal/ec2/${id}`, title: `EC2 Instance Connect: ${id}` })} />;
  if (page === "s3") body = <S3Page />;
  if (page === "kms") body = <KMSPage />;
  if (page === "organizations") body = <OrganizationsPage />;
  if (page === "controltower") body = <ControlTowerPage />;
  if (page === "lambda") body = <LambdaPage manifest={capQ.data} />;
  if (page === "elbv2") body = <LoadBalancersPage manifest={capQ.data} />;
  if (page === "edge") body = <EdgePage manifest={capQ.data} />;
  if (page === "data") body = <IntegrationDataPage manifest={capQ.data} />;
  if (page === "ops") body = <OpsSecurityPage manifest={capQ.data} onOpenShell={setShellTarget} />;

  return (
    <ConsoleShell
      session={sessQ.data}
      manifest={capQ.data}
      activePage={page}
      onNavigate={setPage}
      onRoleChanged={() => qc.invalidateQueries()}
      shellTarget={shellTarget}
      onOpenShell={setShellTarget}
    >
      {body}
    </ConsoleShell>
  );
}
