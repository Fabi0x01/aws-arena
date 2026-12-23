import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
  type AwsPropertyFilterDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

interface CADomain {
  name?: string;
  arn?: string;
  status?: string;
  owner?: string;
  repositoryCount?: number;
}
interface CARepo {
  name?: string;
  domainName?: string;
  arn?: string;
  description?: string;
}
interface CAPackage {
  format?: string;
  namespace?: string;
  package?: string;
}

interface ConnInstructions {
  domain: string;
  repo: string;
  token: string;
  npmEp: string;
  pypiEp: string;
  mavenEp: string;
}

export function CodeArtifactPage() {
  useLayoutContentType("table");
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "repositories" ? "repositories" : route.view === "packages" ? "packages" : "domains";

  const domainsQ = useQuery({
    queryKey: ["codeartifact", "domains", activeRegion],
    queryFn: () =>
      awsRest<{ domains?: CADomain[] }>("codeartifact", "ListDomains", "POST", "/v1/domains", {
        region: activeRegion,
        body: {},
        parseJson: true,
      }),
  });
  const reposQ = useQuery({
    queryKey: ["codeartifact", "repos", activeRegion],
    queryFn: () =>
      awsRest<{ repositories?: CARepo[] }>("codeartifact", "ListRepositories", "POST", "/v1/repositories", {
        region: activeRegion,
        body: {},
        parseJson: true,
      }),
    enabled: view === "repositories" || view === "packages",
  });

  const domains = useMemo(() => domainsQ.data?.domains ?? [], [domainsQ.data?.domains]);
  const repos = useMemo(() => reposQ.data?.repositories ?? [], [reposQ.data?.repositories]);
  const [pkgDomain, setPkgDomain] = useState("");
  const [pkgRepo, setPkgRepo] = useState("");
  const effDomain = pkgDomain || domains[0]?.name || "";
  const effRepo = pkgRepo || repos.find((r) => !effDomain || r.domainName === effDomain)?.name || repos[0]?.name || "";

  const pkgsQ = useQuery({
    queryKey: ["codeartifact", "pkgs", activeRegion, effDomain, effRepo],
    queryFn: () =>
      awsRest<{ packages?: CAPackage[] }>(
        "codeartifact",
        "ListPackages",
        "POST",
        `/v1/packages?domain=${encodeURIComponent(effDomain)}&repository=${encodeURIComponent(effRepo)}`,
        { region: activeRegion, body: {}, parseJson: true },
      ),
    enabled: view === "packages" && Boolean(effDomain) && Boolean(effRepo),
  });
  const pkgs = useMemo(() => pkgsQ.data?.packages ?? [], [pkgsQ.data?.packages]);

  const domCols = useMemo<AwsColumnDef<CADomain>[]>(
    () => [
      { id: "name", header: "Domain name", alwaysVisible: true, sortValue: (r) => r.name || "", cell: (r) => r.name || "—" },
      {
        id: "status",
        header: "Status",
        cell: (r) => <StatusIndicator type="success">{r.status || "Active"}</StatusIndicator>,
      },
      { id: "repos", header: "Repositories", cell: (r) => String(r.repositoryCount ?? 0) },
      { id: "owner", header: "Domain owner", cell: (r) => r.owner || "—" },
      { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.arn} copyLabel="ARN" /> },
    ],
    [],
  );
  const domFilters = useMemo<AwsPropertyFilterDef<CADomain>[]>(
    () => [
      { key: "name", propertyLabel: "Domain name", getValue: (r) => r.name },
      { key: "status", propertyLabel: "Status", getValue: (r) => r.status || "Active" },
    ],
    [],
  );
  const repoCols = useMemo<AwsColumnDef<CARepo>[]>(
    () => [
      { id: "name", header: "Repository", alwaysVisible: true, sortValue: (r) => r.name || "", cell: (r) => r.name || "—" },
      { id: "domain", header: "Domain", cell: (r) => r.domainName || "—" },
      { id: "desc", header: "Description", cell: (r) => r.description || "—" },
      { id: "arn", header: "ARN", cell: (r) => <AwsCopyableValue value={r.arn} copyLabel="ARN" /> },
    ],
    [],
  );
  const repoFilters = useMemo<AwsPropertyFilterDef<CARepo>[]>(
    () => [
      { key: "name", propertyLabel: "Repository", getValue: (r) => r.name },
      { key: "domain", propertyLabel: "Domain", getValue: (r) => r.domainName },
    ],
    [],
  );
  const pkgCols = useMemo<AwsColumnDef<CAPackage>[]>(
    () => [
      { id: "pkg", header: "Package", alwaysVisible: true, sortValue: (r) => r.package || "", cell: (r) => r.package || "—" },
      { id: "fmt", header: "Format", cell: (r) => r.format || "—" },
      { id: "ns", header: "Namespace", cell: (r) => r.namespace || "—" },
    ],
    [],
  );

  const domCol = useAwsCollection({
    items: domains,
    columnDefinitions: domCols,
    filteringProperties: domFilters,
    trackBy: (r) => r.name || "",
    storageKey: "ca.domains",
    selectionType: "single",
    emptyTitle: "No domains",
    emptySubtitle: "Create a CodeArtifact domain to organize repositories and packages.",
  });
  const repoCol = useAwsCollection({
    items: repos,
    columnDefinitions: repoCols,
    filteringProperties: repoFilters,
    trackBy: (r) => `${r.domainName}/${r.name}`,
    storageKey: "ca.repos",
    selectionType: "single",
    emptyTitle: "No repositories",
    emptySubtitle: "Create a repository inside a domain to store npm, pip, or Maven packages.",
  });
  const pkgCol = useAwsCollection({
    items: pkgs,
    columnDefinitions: pkgCols,
    trackBy: (r) => `${r.format}/${r.namespace}/${r.package}`,
    storageKey: "ca.pkgs",
    emptyTitle: "No packages",
  });

  const selDom = domCol.selectedItems[0];
  const selRepo = repoCol.selectedItems[0];

  useEffect(() => {
    if (view === "domains" && selDom) {
      setSplitPanel({
        header: `Domain: ${selDom.name}`,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Domain name", value: selDom.name || "—" },
              { label: "Status", value: selDom.status || "Active" },
              { label: "Repositories", value: String(selDom.repositoryCount ?? 0) },
              { label: "Domain owner", value: selDom.owner || "—" },
              { label: "ARN", value: <AwsCopyableValue value={selDom.arn} copyLabel="ARN" /> },
            ]}
          />
        ),
      });
    } else if (view === "repositories" && selRepo) {
      setSplitPanel({
        header: `Repository: ${selRepo.name}`,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Repository name", value: selRepo.name || "—" },
              { label: "Domain", value: selRepo.domainName || "—" },
              { label: "Description", value: selRepo.description || "—" },
              { label: "ARN", value: <AwsCopyableValue value={selRepo.arn} copyLabel="ARN" /> },
            ]}
          />
        ),
      });
    } else {
      clearSplitPanel();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, selDom, selRepo]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const [createOpen, setCreateOpen] = useState(false);
  const [nameInput, setNameInput] = useState("");
  const [domainInput, setDomainInput] = useState("");
  const [descInput, setDescInput] = useState("");
  const [busy, setBusy] = useState(false);
  const [connInstructions, setConnInstructions] = useState<ConnInstructions | null>(null);
  const [connTab, setConnTab] = useState("npm");
  const [deleteTarget, setDeleteTarget] = useState<{ kind: "domain" | "repository"; name: string; domainName?: string } | null>(null);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const handleCreate = async () => {
    if (!nameInput.trim()) return;
    setBusy(true);
    try {
      const n = nameInput.trim();
      if (view === "domains") {
        await awsRest("codeartifact", "CreateDomain", "POST", `/v1/domain?domain=${encodeURIComponent(n)}`, {
          region: activeRegion,
          body: {},
          parseJson: true,
        });
        await qc.invalidateQueries({ queryKey: ["codeartifact", "domains"] });
      } else {
        const d = domainInput.trim() || domains[0]?.name || "default";
        await awsRest(
          "codeartifact",
          "CreateRepository",
          "POST",
          `/v1/repository?domain=${encodeURIComponent(d)}&repository=${encodeURIComponent(n)}`,
          { region: activeRegion, body: descInput.trim() ? { description: descInput.trim() } : {}, parseJson: true },
        );
        await qc.invalidateQueries({ queryKey: ["codeartifact", "repos"] });
      }
      notifySuccess(`Created ${n}`);
      setCreateOpen(false);
      setNameInput("");
      setDescInput("");
    } catch (e) {
      notifyError("Create failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const confirmDelete = async () => {
    if (!deleteTarget) return;
    setBusy(true);
    try {
      if (deleteTarget.kind === "domain") {
        await awsRest(
          "codeartifact",
          "DeleteDomain",
          "DELETE",
          `/v1/domain?domain=${encodeURIComponent(deleteTarget.name)}`,
          { region: activeRegion },
        );
        domCol.setSelectedItems([]);
        await qc.invalidateQueries({ queryKey: ["codeartifact", "domains"] });
      } else {
        await awsRest(
          "codeartifact",
          "DeleteRepository",
          "DELETE",
          `/v1/repository?domain=${encodeURIComponent(deleteTarget.domainName || "")}&repository=${encodeURIComponent(deleteTarget.name)}`,
          { region: activeRegion },
        );
        repoCol.setSelectedItems([]);
        await qc.invalidateQueries({ queryKey: ["codeartifact", "repos"] });
      }
      notifySuccess(`Deleted ${deleteTarget.kind} ${deleteTarget.name}`);
      setDeleteTarget(null);
      clearSplitPanel();
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const openConnectionInstructions = async () => {
    const d = selRepo?.domainName || selDom?.name || domains[0]?.name;
    const repo = selRepo?.name || repos.find((r) => r.domainName === d)?.name || repos[0]?.name || "<repository>";
    if (!d) return;
    const origin = typeof window !== "undefined" ? window.location.origin : "";
    try {
      const res = await awsRest<{ authorizationToken?: string }>(
        "codeartifact",
        "GetAuthorizationToken",
        "POST",
        `/v1/authorization-token?domain=${encodeURIComponent(d)}`,
        { region: activeRegion, body: {}, parseJson: true },
      );
      const token = res.authorizationToken || "";
      let npmEp = `${origin}/codeartifact/npm/${d}/${repo}/`;
      let pypiEp = `${origin}/codeartifact/pypi/${d}/${repo}/`;
      let mavenEp = `${origin}/codeartifact/maven/${d}/${repo}/`;
      if (repo !== "<repository>") {
        for (const [fmt, assign] of [
          ["npm", (u: string) => (npmEp = u)],
          ["pypi", (u: string) => (pypiEp = u)],
          ["maven", (u: string) => (mavenEp = u)],
        ] as Array<[string, (u: string) => void]>) {
          try {
            const ep = await awsRest<{ repositoryEndpoint?: string }>(
              "codeartifact",
              "GetRepositoryEndpoint",
              "POST",
              `/v1/repository/endpoint?domain=${encodeURIComponent(d)}&repository=${encodeURIComponent(repo)}&format=${fmt}`,
              { region: activeRegion, body: {}, parseJson: true },
            );
            if (ep.repositoryEndpoint) assign(ep.repositoryEndpoint);
          } catch {
            // keep origin-derived endpoint
          }
        }
      }
      setConnInstructions({ domain: d, repo, token, npmEp, pypiEp, mavenEp });
      setConnTab("npm");
    } catch (e) {
      notifyError("GetAuthorizationToken failed", errMsg(e));
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title={`Create ${view === "domains" ? "domain" : "repository"}`}
        description="Create an AWS CodeArtifact domain or repository for storing software packages."
        service="codeartifact"
        view={view}
        iconId="codeartifact"
        submitLabel={view === "domains" ? "Create domain" : "Create repository"}
        loading={busy}
        submitDisabled={!nameInput.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">Details</Header>}>
          <SpaceBetween size="m">
            {view === "repositories" && (
              <FormField label="Domain">
                <Input
                  value={domainInput || domains[0]?.name || ""}
                  onChange={({ detail }) => setDomainInput(detail.value)}
                  placeholder="my-domain"
                />
              </FormField>
            )}
            <FormField label={view === "domains" ? "Domain name" : "Repository name"}>
              <Input
                value={nameInput}
                onChange={({ detail }) => setNameInput(detail.value)}
                placeholder={view === "domains" ? "my-domain" : "npm-store"}
              />
            </FormField>
            {view === "repositories" && (
              <FormField label="Description (optional)">
                <Input value={descInput} onChange={({ detail }) => setDescInput(detail.value)} />
              </FormField>
            )}
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {domainsQ.error && <AccessDeniedAlert error={domainsQ.error} />}
      {reposQ.error && view === "repositories" && <AccessDeniedAlert error={reposQ.error} />}
      {pkgsQ.error && view === "packages" && <AccessDeniedAlert error={pkgsQ.error} />}

      {view === "domains" && (
        <Table
          {...domCol.tableProps}
          variant="full-page"
          loading={domainsQ.isLoading}
          header={
            <Header
              variant="h1"
              counter={`(${domains.length})`}
              info={<AwsInfoLink service="codeartifact" view="domains" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh domains" onClick={() => void domainsQ.refetch()} />
                  <Button disabled={domains.length === 0} onClick={() => void openConnectionInstructions()}>
                    View connection instructions
                  </Button>
                  <Button
                    disabled={!selDom?.name}
                    onClick={() => selDom?.name && setDeleteTarget({ kind: "domain", name: selDom.name })}
                  >
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>
                    Create domain
                  </Button>
                </SpaceBetween>
              }
            >
              Domains
            </Header>
          }
        />
      )}

      {view === "repositories" && (
        <Table
          {...repoCol.tableProps}
          variant="full-page"
          loading={reposQ.isLoading}
          header={
            <Header
              variant="h1"
              counter={`(${repos.length})`}
              info={<AwsInfoLink service="codeartifact" view="repositories" />}
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" ariaLabel="Refresh repositories" onClick={() => void reposQ.refetch()} />
                  <Button disabled={domains.length === 0} onClick={() => void openConnectionInstructions()}>
                    View connection instructions
                  </Button>
                  <Button
                    disabled={!selRepo?.name}
                    onClick={() =>
                      selRepo?.name &&
                      setDeleteTarget({ kind: "repository", name: selRepo.name, domainName: selRepo.domainName })
                    }
                  >
                    Delete
                  </Button>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>
                    Create repository
                  </Button>
                </SpaceBetween>
              }
            >
              Repositories
            </Header>
          }
        />
      )}

      {view === "packages" && (
        <Table
          {...pkgCol.tableProps}
          variant="full-page"
          loading={pkgsQ.isLoading}
          header={
            <Header
              variant="h1"
              counter={`(${pkgs.length})`}
              info={<AwsInfoLink service="codeartifact" view="packages" />}
              actions={
                <Button iconName="refresh" ariaLabel="Refresh packages" onClick={() => void pkgsQ.refetch()} />
              }
            >
              Packages
            </Header>
          }
          filter={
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
                  options={repos
                    .filter((r) => !effDomain || r.domainName === effDomain)
                    .map((r) => ({ value: r.name || "", label: r.name || "" }))}
                  placeholder="Select repository"
                />
              </FormField>
            </SpaceBetween>
          }
        />
      )}

      <Modal
        visible={connInstructions !== null}
        size="large"
        onDismiss={() => setConnInstructions(null)}
        header="Connection instructions"
        footer={
          <Button variant="primary" onClick={() => setConnInstructions(null)}>
            Close
          </Button>
        }
      >
        {connInstructions ? (
          <Tabs
            activeTabId={connTab}
            onChange={({ detail }) => setConnTab(detail.activeTabId)}
            tabs={[
              {
                id: "npm",
                label: "npm",
                content: (
                  <SpaceBetween size="m">
                    <FormField label="Configure npm registry">
                      <AwsCopyableValue value={`npm config set registry ${connInstructions.npmEp}`} copyLabel="npm registry command" />
                    </FormField>
                    <FormField label="Set authorization token">
                      <AwsCopyableValue
                        value={`npm config set ${connInstructions.npmEp.replace(/^https?:/, "")}:_authToken=${connInstructions.token}`}
                        copyLabel="npm auth command"
                      />
                    </FormField>
                  </SpaceBetween>
                ),
              },
              {
                id: "pip",
                label: "pip",
                content: (
                  <FormField label="Configure pip index URL">
                    <AwsCopyableValue
                      value={`pip config set global.index-url ${connInstructions.pypiEp.replace(/^(https?:\/\/)/, `$1aws:${connInstructions.token}@`)}simple/`}
                      copyLabel="pip config command"
                    />
                  </FormField>
                ),
              },
              {
                id: "twine",
                label: "twine",
                content: (
                  <FormField label="Publish with twine">
                    <AwsCopyableValue
                      value={`twine upload --repository-url ${connInstructions.pypiEp} -u aws -p ${connInstructions.token} dist/*`}
                      copyLabel="twine upload command"
                    />
                  </FormField>
                ),
              },
              {
                id: "mvn",
                label: "mvn",
                content: (
                  <SpaceBetween size="m">
                    <FormField label="Repository URL">
                      <AwsCopyableValue value={connInstructions.mavenEp} copyLabel="Maven URL" />
                    </FormField>
                    <FormField label="Username">
                      <AwsCopyableValue value="aws" copyLabel="Maven username" />
                    </FormField>
                    <FormField label="Authorization token (password)">
                      <AwsCopyableValue value={connInstructions.token} copyLabel="authorization token" />
                    </FormField>
                  </SpaceBetween>
                ),
              },
            ]}
          />
        ) : null}
      </Modal>

      <AwsConfirmDeleteModal
        visible={deleteTarget !== null}
        title={`Delete ${deleteTarget?.kind || "resource"}`}
        resourceType={deleteTarget?.kind || "resource"}
        resourceNames={deleteTarget ? [deleteTarget.name] : []}
        loading={busy}
        onDismiss={() => setDeleteTarget(null)}
        onConfirm={() => void confirmDelete()}
      />
    </SpaceBetween>
  );
}
