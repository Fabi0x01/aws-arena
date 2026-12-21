import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface CADomain { name?: string; arn?: string; status?: string; owner?: string; repositoryCount?: number; }
interface CARepo { name?: string; domainName?: string; arn?: string; description?: string; }
interface CAPackage { format?: string; namespace?: string; package?: string; }

export function CodeArtifactPage() {
  useLayoutContentType("table");
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "repositories" ? "repositories" : route.view === "packages" ? "packages" : "domains";

  const domainsQ = useQuery({
    queryKey: ["codeartifact", "domains", activeRegion],
    queryFn: () => awsRest<{ domains?: CADomain[] }>("codeartifact", "ListDomains", "POST", "/v1/domains", { region: activeRegion, body: {}, parseJson: true }),
    enabled: view === "domains" || view === "repositories" || view === "packages",
  });
  const reposQ = useQuery({
    queryKey: ["codeartifact", "repos", activeRegion],
    queryFn: () => awsRest<{ repositories?: CARepo[] }>("codeartifact", "ListRepositories", "POST", "/v1/repositories", { region: activeRegion, body: {}, parseJson: true }),
    enabled: view === "repositories" || view === "packages",
  });

  const domains = useMemo(() => domainsQ.data?.domains ?? [], [domainsQ.data?.domains]);
  const repos = useMemo(() => reposQ.data?.repositories ?? [], [reposQ.data?.repositories]);
  const [pkgDomain, setPkgDomain] = useState("");
  const [pkgRepo, setPkgRepo] = useState("");
  const effDomain = pkgDomain || domains[0]?.name || "";
  const effRepo = pkgRepo || repos[0]?.name || "";

  const pkgsQ = useQuery({
    queryKey: ["codeartifact", "pkgs", activeRegion, effDomain, effRepo],
    queryFn: () =>
      awsRest<{ packages?: CAPackage[] }>(
        "codeartifact", "ListPackages", "POST",
        `/v1/packages?domain=${encodeURIComponent(effDomain)}&repository=${encodeURIComponent(effRepo)}`,
        { region: activeRegion, body: {}, parseJson: true },
      ),
    enabled: view === "packages" && !!effDomain && !!effRepo,
  });
  const pkgs = useMemo(() => pkgsQ.data?.packages ?? [], [pkgsQ.data?.packages]);

  const domCols = useMemo<AwsColumnDef<CADomain>[]>(() => [
    { id: "name", header: "Domain name", alwaysVisible: true, sortValue: (r) => r.name || "", cell: (r) => r.name || "—" },
    { id: "status", header: "Status", cell: (r) => <StatusIndicator type="success">{r.status || "Active"}</StatusIndicator> },
    { id: "repos", header: "Repositories", cell: (r) => String(r.repositoryCount ?? 0) },
    { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.arn} copyLabel="ARN" /> },
  ], []);
  const repoCols = useMemo<AwsColumnDef<CARepo>[]>(() => [
    { id: "name", header: "Repository", alwaysVisible: true, sortValue: (r) => r.name || "", cell: (r) => r.name || "—" },
    { id: "domain", header: "Domain", cell: (r) => r.domainName || "—" },
    { id: "desc", header: "Description", cell: (r) => r.description || "—" },
    { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.arn} copyLabel="ARN" /> },
  ], []);
  const pkgCols = useMemo<AwsColumnDef<CAPackage>[]>(() => [
    { id: "pkg", header: "Package", alwaysVisible: true, sortValue: (r) => r.package || "", cell: (r) => r.package || "—" },
    { id: "fmt", header: "Format", cell: (r) => r.format || "—" },
    { id: "ns", header: "Namespace", cell: (r) => r.namespace || "—" },
  ], []);

  const domCol = useAwsCollection({ items: domains, columnDefinitions: domCols, trackBy: (r) => r.name || "", storageKey: "ca.domains", selectionType: "single", emptyTitle: "No CodeArtifact domains" });
  const repoCol = useAwsCollection({ items: repos, columnDefinitions: repoCols, trackBy: (r) => `${r.domainName}/${r.name}`, storageKey: "ca.repos", selectionType: "single", emptyTitle: "No CodeArtifact repositories" });
  const pkgCol = useAwsCollection({ items: pkgs, columnDefinitions: pkgCols, trackBy: (r) => `${r.format}/${r.namespace}/${r.package}`, storageKey: "ca.pkgs", emptyTitle: "No packages" });

  const [createOpen, setCreateOpen] = useState(false);
  const [nameInput, setNameInput] = useState("");
  const [domainInput, setDomainInput] = useState("");
  const [busy, setBusy] = useState(false);
  const [authTokenModal, setAuthTokenModal] = useState<string | null>(null);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreate = async () => {
    if (!nameInput.trim()) return;
    setBusy(true);
    try {
      const n = nameInput.trim();
      if (view === "domains") {
        await awsRest("codeartifact", "CreateDomain", "POST", `/v1/domain?domain=${encodeURIComponent(n)}`, { region: activeRegion, body: {}, parseJson: true });
        await qc.invalidateQueries({ queryKey: ["codeartifact", "domains"] });
      } else {
        const d = domainInput.trim() || domains[0]?.name || "default";
        await awsRest("codeartifact", "CreateRepository", "POST", `/v1/repository?domain=${encodeURIComponent(d)}&repository=${encodeURIComponent(n)}`, { region: activeRegion, body: {}, parseJson: true });
        await qc.invalidateQueries({ queryKey: ["codeartifact", "repos"] });
      }
      notifySuccess(`Created ${n}`);
      setCreateOpen(false);
      setNameInput("");
    } catch (e) {
      notifyError("Create failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    try {
      if (view === "domains" && domCol.selectedItems[0]?.name) {
        await awsRest("codeartifact", "DeleteDomain", "DELETE", `/v1/domain?domain=${encodeURIComponent(domCol.selectedItems[0].name)}`, { region: activeRegion });
        await qc.invalidateQueries({ queryKey: ["codeartifact", "domains"] });
      } else if (view === "repositories" && repoCol.selectedItems[0]?.name) {
        const r = repoCol.selectedItems[0];
        await awsRest("codeartifact", "DeleteRepository", "DELETE", `/v1/repository?domain=${encodeURIComponent(r.domainName || "")}&repository=${encodeURIComponent(r.name || "")}`, { region: activeRegion });
        await qc.invalidateQueries({ queryKey: ["codeartifact", "repos"] });
      }
      notifySuccess("Deleted resource");
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    }
  };

  const getToken = async () => {
    const d = repoCol.selectedItems[0]?.domainName || domCol.selectedItems[0]?.name || domains[0]?.name;
    const repo = repoCol.selectedItems[0]?.name || repos[0]?.name || "<repo>";
    if (!d) return;
    try {
      const res = await awsRest<{ authorizationToken?: string }>(
        "codeartifact", "GetAuthorizationToken", "POST", `/v1/authorization-token?domain=${encodeURIComponent(d)}`,
        { region: activeRegion, body: {}, parseJson: true },
      );
      const tok = res.authorizationToken || "";
      let npmEp = `http://127.0.0.1:4566/codeartifact/npm/${d}/${repo}/`;
      let pypiEp = `http://127.0.0.1:4566/codeartifact/pypi/${d}/${repo}/`;
      let mavenEp = `http://127.0.0.1:4566/codeartifact/maven/${d}/${repo}/`;
      if (repo !== "<repo>") {
        try {
          const ep = await awsRest<{ repositoryEndpoint?: string }>(
            "codeartifact", "GetRepositoryEndpoint", "POST",
            `/v1/repository/endpoint?domain=${encodeURIComponent(d)}&repository=${encodeURIComponent(repo)}&format=npm`,
            { region: activeRegion, body: {}, parseJson: true },
          );
          if (ep.repositoryEndpoint) npmEp = ep.repositoryEndpoint;
        } catch {
          // keep default endpoint hint
        }
      }
      setAuthTokenModal(
        [
          `# npm`,
          `npm config set registry ${npmEp}`,
          `npm config set ${npmEp.replace(/^https?:/, "")}:_authToken=${tok}`,
          ``,
          `# pip / twine`,
          `pip config set global.index-url ${pypiEp.replace("http://", `http://aws:${tok}@`)}simple/`,
          ``,
          `# Maven (settings.xml)`,
          `# Server URL: ${mavenEp}  Username: aws  Password: ${tok}`,
          ``,
          `# Raw Authorization Token`,
          tok,
        ].join("\n"),
      );
    } catch (e) {
      notifyError("GetAuthorizationToken failed", errMsg(e));
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title={`Create CodeArtifact ${view === "domains" ? "domain" : "repository"}`}
        description="Provision an artifact registry domain or repository backed by Floci."
        service="codeartifact"
        view={view}
        iconId="codeartifact"
        submitLabel={view === "domains" ? "Create domain" : "Create repository"}
        loading={busy}
        submitDisabled={!nameInput.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={handleCreate}
      >
        <Container header={<Header variant="h2">Details</Header>}>
          <SpaceBetween size="m">
            {view === "repositories" && (
              <FormField label="Domain">
                <Input value={domainInput || domains[0]?.name || ""} onChange={({ detail }) => setDomainInput(detail.value)} placeholder="my-domain" />
              </FormField>
            )}
            <FormField label={view === "domains" ? "Domain name" : "Repository name"}>
              <Input value={nameInput} onChange={({ detail }) => setNameInput(detail.value)} placeholder={view === "domains" ? "my-domain" : "npm-store"} />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="codeartifact" view={view} />}
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button disabled={domains.length === 0} onClick={getToken}>View connection token</Button>
            {view !== "packages" && (
              <>
                <Button disabled={(view === "domains" ? domCol : repoCol).selectedItems.length === 0} onClick={handleDelete}>Delete</Button>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>Create</Button>
              </>
            )}
          </SpaceBetween>
        }
      >
        <SpaceBetween direction="horizontal" size="xs" alignItems="center">
          <ServiceIcon id="codeartifact" size="md" />
          <span>AWS CodeArtifact</span>
        </SpaceBetween>
      </Header>
      {domainsQ.error && <AccessDeniedAlert error={domainsQ.error} />}
      {reposQ.error && view === "repositories" && <AccessDeniedAlert error={reposQ.error} />}
      {pkgsQ.error && view === "packages" && <AccessDeniedAlert error={pkgsQ.error} />}
      {view === "domains" && <Table {...domCol.tableProps} header={<Header variant="h2" counter={`(${domains.length})`}>Domains</Header>} loading={domainsQ.isLoading} />}
      {view === "repositories" && <Table {...repoCol.tableProps} header={<Header variant="h2" counter={`(${repos.length})`}>Repositories</Header>} loading={reposQ.isLoading} />}
      {view === "packages" && (
        <SpaceBetween size="m">
          <Container header={<Header variant="h2">Filter</Header>}>
            <SpaceBetween direction="horizontal" size="m">
              <FormField label="Domain">
                <Select
                  selectedOption={effDomain ? { value: effDomain, label: effDomain } : null}
                  onChange={({ detail }) => setPkgDomain(detail.selectedOption.value || "")}
                  options={domains.map((d) => ({ value: d.name || "", label: d.name || "" }))}
                  placeholder="Select domain"
                />
              </FormField>
              <FormField label="Repository">
                <Select
                  selectedOption={effRepo ? { value: effRepo, label: effRepo } : null}
                  onChange={({ detail }) => setPkgRepo(detail.selectedOption.value || "")}
                  options={repos.filter((r) => !effDomain || r.domainName === effDomain).map((r) => ({ value: r.name || "", label: r.name || "" }))}
                  placeholder="Select repository"
                />
              </FormField>
            </SpaceBetween>
          </Container>
          <Table {...pkgCol.tableProps} header={<Header variant="h2" counter={`(${pkgs.length})`}>Packages</Header>} loading={pkgsQ.isLoading} />
        </SpaceBetween>
      )}
      <Modal visible={authTokenModal !== null} onDismiss={() => setAuthTokenModal(null)} header="CodeArtifact authorization token" footer={<Button variant="primary" onClick={() => setAuthTokenModal(null)}>Close</Button>}>
        <Textarea rows={8} readOnly value={authTokenModal || ""} />
      </Modal>
    </SpaceBetween>
  );
}
