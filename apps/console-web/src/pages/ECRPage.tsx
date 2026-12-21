import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Checkbox from "@cloudscape-design/components/checkbox";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
import ExpandableSection from "@cloudscape-design/components/expandable-section";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import Tiles from "@cloudscape-design/components/tiles";
import Toggle from "@cloudscape-design/components/toggle";
import { fetchECROverview, type ECRImage, type ECRRepository } from "../api";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { ResourceLabel } from "../components/ResourceTable";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

const TARGET = "AmazonEC2ContainerRegistry_V20150921";
const SAMPLE_LIFECYCLE = JSON.stringify(
  {
    rules: [
      {
        rulePriority: 1,
        description: "Expire untagged images older than 14 days",
        selection: { tagStatus: "untagged", countType: "sinceImagePushed", countUnit: "days", countNumber: 14 },
        action: { type: "expire" },
      },
    ],
  },
  null,
  2,
);

interface ScanFinding {
  name: string;
  severity: string;
  description: string;
  uri?: string;
}

function fmtBytes(n: number): string {
  if (!n) return "0 B";
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / (1024 * 1024)).toFixed(2)} MB`;
}

export function ECRPage() {
  const qc = useQueryClient();
  const { activeRegion, notifySuccess, notifyError, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  useLayoutContentType("table");
  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ["ecr-overview", activeRegion],
    queryFn: () => fetchECROverview(activeRegion),
  });

  const [selectedDigest, setSelectedDigest] = useState<string | null>(null);
  const [scanFindings, setScanFindings] = useState<ScanFinding[]>([]);
  const [scanStatus, setScanStatus] = useState<string>("");
  const [scanError, setScanError] = useState<string>("");
  const lastSplitDigestRef = useRef<string | null>(null);
  const selectedDigestRef = useRef<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [deleteTargets, setDeleteTargets] = useState<ECRRepository[] | null>(null);
  const [pushOpen, setPushOpen] = useState(false);
  const [repoName, setRepoName] = useState("");
  const [mutability, setMutability] = useState("MUTABLE");
  const [scanOnPushCreate, setScanOnPushCreate] = useState(false);
  const [forceDelete, setForceDelete] = useState(true);
  const [policyDraft, setPolicyDraft] = useState("");
  const [lifecycleDraft, setLifecycleDraft] = useState("");
  const [hydratedRepo, setHydratedRepo] = useState<string | null>(null);
  const [tagKey, setTagKey] = useState("");
  const [tagVal, setTagVal] = useState("");
  const [busy, setBusy] = useState(false);
  const [regSettingsOpen, setRegSettingsOpen] = useState(false);
  const [ptcPrefix, setPtcPrefix] = useState("");
  const [ptcUpstream, setPtcUpstream] = useState("public.ecr.aws");
  const [scanTypeDraft, setScanTypeDraft] = useState<"BASIC" | "ENHANCED">("BASIC");

  const regScanQ = useQuery({
    queryKey: ["ecr-registry-scan", activeRegion],
    queryFn: async () => {
      const res = await awsJson<{ scanningConfiguration?: { scanType?: "BASIC" | "ENHANCED" } }>(
        "ecr", TARGET, "GetRegistryScanningConfiguration", {}, "1.1", activeRegion,
      );
      const st = res.scanningConfiguration?.scanType === "ENHANCED" ? "ENHANCED" : "BASIC";
      setScanTypeDraft(st);
      return st;
    },
    enabled: regSettingsOpen,
  });

  const ptcQ = useQuery({
    queryKey: ["ecr-ptc-rules", activeRegion],
    queryFn: async () => {
      const res = await awsJson<{ pullThroughCacheRules?: Array<{ ecrRepositoryPrefix: string; upstreamRegistryUrl: string; createdAt?: number }> }>(
        "ecr", TARGET, "DescribePullThroughCacheRules", {}, "1.1", activeRegion,
      );
      return res.pullThroughCacheRules ?? [];
    },
    enabled: regSettingsOpen,
  });

  const repos = data?.repositories ?? [];
  const selectRepoRef = useRef<((items: readonly ECRRepository[]) => void) | null>(null);
  const repoColumns = useMemo<AwsColumnDef<ECRRepository>[]>(
    () => [
      {
        id: "name",
        header: "Repository name",
        alwaysVisible: true,
        sortValue: (r) => r.repositoryName,
        cell: (r) => (
          <ResourceLabel type="repository">
            <Link onFollow={() => selectRepoRef.current?.([r])}>{r.repositoryName}</Link>
          </ResourceLabel>
        ),
      },
      {
        id: "uri",
        header: "URI",
        sortValue: (r) => r.repositoryUri,
        cell: (r) => <AwsCopyableValue value={r.repositoryUri} copyLabel="Repository URI" />,
      },
      {
        id: "mut",
        header: "Tag mutability",
        sortValue: (r) => r.imageTagMutability || "MUTABLE",
        cell: (r) => r.imageTagMutability || "MUTABLE",
      },
      {
        id: "scan",
        header: "Scan on push",
        sortValue: (r) => (r.imageScanningConfiguration?.scanOnPush ? "Enabled" : "Disabled"),
        cell: (r) => (r.imageScanningConfiguration?.scanOnPush ? "Enabled" : "Disabled"),
      },
      {
        id: "imgs",
        header: "Images",
        sortValue: (r) => (data?.images?.[r.repositoryName] ?? []).length,
        cell: (r) => (data?.images?.[r.repositoryName] ?? []).length,
      },
      {
        id: "created",
        header: "Created at",
        sortValue: (r) => r.createdAt || 0,
        cell: (r) => (r.createdAt ? new Date(r.createdAt * 1000).toLocaleString() : "-"),
      },
    ],
    [data?.images],
  );

  const repoCol = useAwsCollection<ECRRepository>({
    items: repos,
    columnDefinitions: repoColumns,
    trackBy: (r) => r.repositoryName,
    storageKey: "ecr.repositories",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter repositories",
    filteringProperties: [
      { key: "name", propertyLabel: "Repository name", getValue: (r) => r.repositoryName },
      { key: "uri", propertyLabel: "URI", getValue: (r) => r.repositoryUri },
      { key: "mutability", propertyLabel: "Tag mutability", getValue: (r) => r.imageTagMutability || "MUTABLE" },
      { key: "scanOnPush", propertyLabel: "Scan on push", getValue: (r) => (r.imageScanningConfiguration?.scanOnPush ? "Enabled" : "Disabled") },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: isLoading,
    emptyTitle: "No repositories",
    emptySubtitle: "Create a private repository to push and pull Docker images locally.",
    emptyAction: (
      <Button variant="primary" onClick={() => { setRepoName(""); setMutability("MUTABLE"); setScanOnPushCreate(false); setCreateOpen(true); }}>
        Create repository
      </Button>
    ),
    tableLabel: "ECR repositories",
  });
  selectRepoRef.current = repoCol.setSelectedItems;

  const endpoint = data?.registry_endpoint || "127.0.0.1:5000";
  const activeRepo: ECRRepository | null = repoCol.selectedItems.length === 1 ? repoCol.selectedItems[0] : null;
  const activeImages: ECRImage[] = activeRepo ? data?.images?.[activeRepo.repositoryName] ?? [] : [];
  const activePolicy = activeRepo ? data?.policies?.[activeRepo.repositoryName] ?? "" : "";
  const activeLifecycle = activeRepo ? data?.lifecycle_policies?.[activeRepo.repositoryName] ?? "" : "";
  const activeTags = activeRepo ? Object.entries(data?.tags?.[activeRepo.repositoryName] ?? {}) : [];
  const activeImage = activeRepo && selectedDigest ? activeImages.find((i) => i.imageDigest === selectedDigest) ?? null : null;
  selectedDigestRef.current = activeImage?.imageDigest ?? null;

  useEffect(() => {
    repoCol.setSelectedItems([]);
    setSelectedDigest(null);
    setHydratedRepo(null);
    setTagKey("");
    setTagVal("");
    setScanError("");
    lastSplitDigestRef.current = null;
    clearSplitPanel();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeRegion, clearSplitPanel]);

  useEffect(() => {
    if (!activeRepo) {
      setSelectedDigest(null);
      setHydratedRepo(null);
      return;
    }
    if (hydratedRepo !== activeRepo.repositoryName) {
      setPolicyDraft(activePolicy);
      setLifecycleDraft(activeLifecycle || SAMPLE_LIFECYCLE);
      setSelectedDigest(null);
      setTagKey("");
      setTagVal("");
      setScanError("");
      lastSplitDigestRef.current = null;
      setHydratedRepo(activeRepo.repositoryName);
    }
  }, [activeRepo, activePolicy, activeLifecycle, hydratedRepo]);

  useEffect(() => {
    if (!activeImage || !activeRepo) {
      setScanFindings([]);
      setScanStatus("");
      setScanError("");
      lastSplitDigestRef.current = null;
      clearSplitPanel();
      return;
    }
    let cancelled = false;
    setScanStatus(activeImage.imageScanStatus?.status || "");
    setScanError("");
    if (activeImage.imageScanStatus?.status === "COMPLETE") {
      awsJson<{ imageScanFindings?: { findings?: ScanFinding[] } }>(
        "ecr",
        TARGET,
        "DescribeImageScanFindings",
        { repositoryName: activeRepo.repositoryName, imageId: { imageDigest: activeImage.imageDigest, imageTag: activeImage.imageTags?.[0] } },
        "1.1",
        activeRegion,
      )
        .then((res) => {
          if (!cancelled) {
            setScanFindings(res.imageScanFindings?.findings ?? []);
            setScanError("");
          }
        })
        .catch((err) => {
          if (!cancelled) {
            setScanFindings([]);
            setScanError(String(err));
          }
        });
    } else {
      setScanFindings([]);
    }
    return () => {
      cancelled = true;
    };
  }, [activeImage?.imageDigest, activeImage?.imageScanStatus?.status, activeRepo?.repositoryName, activeRegion, clearSplitPanel]); // eslint-disable-line react-hooks/exhaustive-deps

  const refresh = () => qc.invalidateQueries({ queryKey: ["ecr-overview"] });

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      await refresh();
    } catch (e) {
      notifyError(`${label} failed`, String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (!activeRepo || !activeImage) {
      lastSplitDigestRef.current = null;
      clearSplitPanel();
      return;
    }
    const isNewImage = lastSplitDigestRef.current !== activeImage.imageDigest;
    lastSplitDigestRef.current = activeImage.imageDigest;
    const desiredOpen = isNewImage ? true : splitPanelOpen;
    const counts = activeImage.imageScanFindingsSummary?.findingSeverityCounts ?? {};
    const countsStr = Object.keys(counts).length > 0
      ? Object.entries(counts).map(([k, v]) => `${k}: ${v}`).join(", ")
      : "No vulnerabilities";
    setSplitPanel({
      open: desiredOpen,
      header: `Image: ${activeImage.imageTags?.join(", ") || activeImage.imageDigest.slice(0, 19)}`,
      content: (
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Digest", value: <AwsCopyableValue value={activeImage.imageDigest} copyLabel="Digest" /> },
              { label: "Size", value: fmtBytes(activeImage.imageSizeInBytes) },
              { label: "Media type", value: <span className="aws-mono" style={{ overflowWrap: "anywhere" }}>{activeImage.imageManifestMediaType || "—"}</span> },
              { label: "Scan status", value: <StatusIndicator type={scanError ? "error" : scanStatus === "COMPLETE" ? "success" : "info"}>{scanError ? "ERROR" : scanStatus || "Not scanned"}</StatusIndicator> },
              { label: "Findings summary", value: countsStr },
            ]}
          />
          {scanError && <Alert type="error" header="Failed to load scan findings">{scanError}</Alert>}
          <Button
            variant="primary"
            loading={busy}
            onClick={() => {
              const targetDigest = activeImage.imageDigest;
              const targetRepo = activeRepo.repositoryName;
              const targetRegion = activeRegion;
              const id: Record<string, string> = { imageDigest: targetDigest };
              if (activeImage.imageTags?.[0]) id.imageTag = activeImage.imageTags[0];
              void run("Image scan completed", async () => {
                await awsJson("ecr", TARGET, "StartImageScan", { repositoryName: targetRepo, imageId: id }, "1.1", targetRegion);
                const desc = await awsJson<{ imageScanFindings?: { findings?: ScanFinding[] }; imageScanStatus?: { status: string } }>(
                  "ecr",
                  TARGET,
                  "DescribeImageScanFindings",
                  { repositoryName: targetRepo, imageId: id },
                  "1.1",
                  targetRegion,
                );
                if (selectedDigestRef.current === targetDigest) {
                  setScanError("");
                  setScanStatus(desc.imageScanStatus?.status || "COMPLETE");
                  setScanFindings(desc.imageScanFindings?.findings ?? []);
                }
              });
            }}
          >
            Start scan
          </Button>
          <Table
            variant="embedded"
            items={scanFindings}
            columnDefinitions={[
              { id: "cve", header: "CVE", cell: (f) => <span className="aws-mono">{f.name}</span> },
              { id: "sev", header: "Severity", cell: (f) => <StatusIndicator type={f.severity === "HIGH" || f.severity === "CRITICAL" ? "error" : "warning"}>{f.severity}</StatusIndicator> },
              { id: "desc", header: "Description", cell: (f) => f.description },
            ]}
            empty={<Box color="text-body-secondary">{scanError ? "Unavailable due to scan error." : "No vulnerabilities found."}</Box>}
          />
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeRepo, activeImage, scanStatus, scanFindings, scanError, busy, activeRegion, splitPanelOpen]);

  const linuxSteps = activeRepo
    ? [
        { title: "1. Retrieve an authentication token and authenticate your Docker client to your registry.", cmd: `aws --endpoint-url http://127.0.0.1:4566 ecr get-login-password --region ${activeRegion} | docker login --username AWS --password-stdin ${endpoint}` },
        { title: "2. Build your Docker image using the following command.", cmd: `docker build -t ${activeRepo.repositoryName}:latest .` },
        { title: "3. After the build completes, tag your image so you can push the image to this repository.", cmd: `docker tag ${activeRepo.repositoryName}:latest ${activeRepo.repositoryUri}:latest` },
        { title: "4. Run the following command to push this image to your newly created AWS repository.", cmd: `docker push ${activeRepo.repositoryUri}:latest` },
      ]
    : [];
  const winSteps = activeRepo
    ? [
        { title: "1. Retrieve an authentication token and authenticate your Docker client to your registry.", cmd: `(Get-ECRLoginCommand -Region ${activeRegion}).Password | docker login --username AWS --password-stdin ${endpoint}` },
        { title: "2. Build your Docker image using the following command.", cmd: `docker build -t ${activeRepo.repositoryName}:latest .` },
        { title: "3. After the build completes, tag your image so you can push the image to this repository.", cmd: `docker tag ${activeRepo.repositoryName}:latest ${activeRepo.repositoryUri}:latest` },
        { title: "4. Run the following command to push this image to your newly created AWS repository.", cmd: `docker push ${activeRepo.repositoryUri}:latest` },
      ]
    : [];
  const pushCommands = linuxSteps.map((s) => s.cmd).join("\n");
  const winPushCommands = winSteps.map((s) => s.cmd).join("\n");

  const codeBlockStyle = {
    margin: 0,
    padding: 10,
    background: "var(--color-background-container-header, rgba(128,128,128,0.12))",
    border: "1px solid var(--color-border-divider-default, rgba(128,128,128,0.25))",
    borderRadius: 6,
    whiteSpace: "pre-wrap" as const,
    fontSize: 12,
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create repository"
        iconId="ecr"
        service="ecr"
        view="repositories"
        description="Store, share, and deploy container software privately within your account."
        submitLabel="Create repository"
        loading={busy}
        submitDisabled={!repoName.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() =>
          run(`Created repository ${repoName.trim()}`, async () => {
            await awsJson(
              "ecr",
              TARGET,
              "CreateRepository",
              {
                repositoryName: repoName.trim(),
                imageTagMutability: mutability,
                imageScanningConfiguration: { scanOnPush: scanOnPushCreate },
              },
              "1.1",
              activeRegion,
            );
            setCreateOpen(false);
          })
        }
        summary={
          <Container header={<Header variant="h2">Summary</Header>}>
            <KeyValuePairs
              columns={1}
              items={[
                { label: "Repository name", value: repoName.trim() || "—" },
                { label: "Visibility", value: "Private" },
                { label: "Tag immutability", value: mutability },
                { label: "Scan on push", value: scanOnPushCreate ? "Enabled" : "Disabled" },
                { label: "Encryption", value: "AES-256" },
              ]}
            />
          </Container>
        }
      >
        <Container header={<Header variant="h2">General settings</Header>}>
          <SpaceBetween size="m">
            <FormField label="Visibility settings">
              <Tiles
                value="private"
                onChange={() => {}}
                columns={2}
                items={[
                  { value: "private", label: "Private", description: "Access managed by IAM and repository policies." },
                  { value: "public", label: "Public (read-only info)", description: "Simulated privately in AWS Arena." },
                ]}
              />
            </FormField>
            <FormField label="Repository name" description="Example: demo/web">
              <Input value={repoName} onChange={({ detail }) => setRepoName(detail.value)} placeholder="demo/web" />
            </FormField>
            <FormField label="Tag immutability">
              <Select
                selectedOption={{ label: mutability, value: mutability }}
                onChange={({ detail }) => setMutability(detail.selectedOption.value || "MUTABLE")}
                options={[
                  { label: "MUTABLE", value: "MUTABLE" },
                  { label: "IMMUTABLE", value: "IMMUTABLE" },
                ]}
              />
            </FormField>
          </SpaceBetween>
        </Container>
        <Container header={<Header variant="h2">Image scan settings</Header>}>
          <Toggle checked={scanOnPushCreate} onChange={({ detail }) => setScanOnPushCreate(detail.checked)}>
            Scan on push
          </Toggle>
        </Container>
        <Container header={<Header variant="h2">Encryption settings</Header>}>
          <Tiles
            value="aes256"
            onChange={() => {}}
            columns={2}
            items={[
              { value: "aes256", label: "AES-256", description: "Server-side encryption managed by Amazon ECR." },
              { value: "kms", label: "AWS KMS", description: "Customer managed key encryption." },
            ]}
          />
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      <AccessDeniedAlert error={error} errors={data?.errors} />
      <Table
        {...repoCol.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={repoCol.headerCounter}
            info={<AwsInfoLink service="ecr" view="repositories" />}
            description={`Local OCI v2 container registry at ${endpoint}`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh repositories" onClick={() => refetch()} />
                <Button disabled={!activeRepo} onClick={() => setPushOpen(true)}>
                  View push commands
                </Button>
                <ButtonDropdown
                  disabled={repoCol.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "push" && activeRepo) setPushOpen(true);
                    else if (detail.id === "delete") setDeleteTargets([...repoCol.selectedItems]);
                  }}
                  items={[
                    { id: "push", text: "View push commands", disabled: !activeRepo },
                    { id: "delete", text: repoCol.selectedItems.length > 1 ? `Delete (${repoCol.selectedItems.length})` : "Delete" },
                  ]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => { setRepoName(""); setMutability("MUTABLE"); setScanOnPushCreate(false); setCreateOpen(true); }}>
                  Create repository
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="ecr" size="md" /><span>Repositories</span></span>
          </Header>
        }
      />

      {activeRepo && (
        <Container header={<Header variant="h2">{activeRepo.repositoryName}</Header>}>
          <Tabs
            tabs={[
              {
                id: "images",
                label: `Images (${activeImages.length})`,
                content: (
                  <Table
                    selectionType="single"
                    selectedItems={activeImage ? [activeImage] : []}
                    onSelectionChange={({ detail }) => setSelectedDigest(detail.selectedItems[0]?.imageDigest || null)}
                    trackBy="imageDigest"
                    items={activeImages}
                    columnDefinitions={[
                      { id: "tags", header: "Image tag", cell: (i) => <Link onFollow={() => setSelectedDigest(i.imageDigest)}>{i.imageTags?.join(", ") || "<untagged>"}</Link> },
                      {
                        id: "digest",
                        header: "Digest",
                        cell: (i) => <span className="aws-mono">{i.imageDigest.slice(0, 23)}…</span>,
                      },
                      { id: "size", header: "Size", cell: (i) => fmtBytes(i.imageSizeInBytes) },
                      { id: "scan", header: "Scan", cell: (i) => i.imageScanStatus?.status || "—" },
                      {
                        id: "pushed",
                        header: "Pushed at",
                        cell: (i) => (i.imagePushedAt ? new Date(i.imagePushedAt * 1000).toLocaleString() : "-"),
                      },
                      {
                        id: "act",
                        header: "Action",
                        cell: (i) => (
                          <Button
                            disabled={busy}
                            onClick={() =>
                              run("Deleted image", async () => {
                                await awsJson("ecr", TARGET, "BatchDeleteImage", { repositoryName: activeRepo.repositoryName, imageIds: [{ imageDigest: i.imageDigest }] }, "1.1", activeRegion);
                                if (selectedDigest === i.imageDigest) setSelectedDigest(null);
                              })
                            }
                          >
                            Delete
                          </Button>
                        ),
                      },
                    ]}
                    empty={<Box color="text-body-secondary">No images pushed yet.</Box>}
                  />
                ),
              },
              {
                id: "lifecycle",
                label: "Lifecycle policy",
                content: (
                  <SpaceBetween size="m">
                    <StatusIndicator type={activeLifecycle ? "success" : "info"}>
                      {activeLifecycle ? "Lifecycle policy active" : "No lifecycle policy"}
                    </StatusIndicator>
                    <FormField label="Lifecycle policy JSON">
                      <Textarea rows={8} className="aws-code-editor" value={lifecycleDraft} onChange={({ detail }) => setLifecycleDraft(detail.value)} />
                    </FormField>
                    <SpaceBetween direction="horizontal" size="xs">
                      <Button
                        variant="primary"
                        loading={busy}
                        onClick={() =>
                          run("Saved lifecycle policy", async () => {
                            JSON.parse(lifecycleDraft);
                            await awsJson("ecr", TARGET, "PutLifecyclePolicy", { repositoryName: activeRepo.repositoryName, lifecyclePolicyText: lifecycleDraft.trim() }, "1.1", activeRegion);
                          })
                        }
                      >
                        Save lifecycle policy
                      </Button>
                      <Button
                        disabled={!activeLifecycle}
                        loading={busy}
                        onClick={() =>
                          run("Deleted lifecycle policy", async () => {
                            await awsJson("ecr", TARGET, "DeleteLifecyclePolicy", { repositoryName: activeRepo.repositoryName }, "1.1", activeRegion);
                            setLifecycleDraft(SAMPLE_LIFECYCLE);
                          })
                        }
                      >
                        Delete lifecycle policy
                      </Button>
                    </SpaceBetween>
                  </SpaceBetween>
                ),
              },
              {
                id: "policy",
                label: "Permissions",
                content: (
                  <SpaceBetween size="m">
                    <StatusIndicator type={activePolicy ? "success" : "info"}>
                      {activePolicy ? "Repository policy attached" : "No repository policy"}
                    </StatusIndicator>
                    <FormField label="Policy JSON" description="Evaluated on both ECR control-plane and OCI v2 push/pull requests.">
                      <Textarea
                        rows={8}
                        className="aws-code-editor"
                        value={policyDraft}
                        onChange={({ detail }) => setPolicyDraft(detail.value)}
                        placeholder='{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"ecr:BatchGetImage","Resource":"*"}]}'
                      />
                    </FormField>
                    <SpaceBetween direction="horizontal" size="xs">
                      <Button
                        variant="primary"
                        loading={busy}
                        onClick={() =>
                          run("Saved repository policy", async () => {
                            JSON.parse(policyDraft.trim());
                            await awsJson("ecr", TARGET, "SetRepositoryPolicy", { repositoryName: activeRepo.repositoryName, policyText: policyDraft.trim() }, "1.1", activeRegion);
                          })
                        }
                      >
                        Save policy
                      </Button>
                      <Button
                        disabled={!activePolicy}
                        loading={busy}
                        onClick={() =>
                          run("Deleted repository policy", async () => {
                            await awsJson("ecr", TARGET, "DeleteRepositoryPolicy", { repositoryName: activeRepo.repositoryName }, "1.1", activeRegion);
                            setPolicyDraft("");
                          })
                        }
                      >
                        Delete policy
                      </Button>
                    </SpaceBetween>
                  </SpaceBetween>
                ),
              },
              {
                id: "settings",
                label: "Settings",
                content: (
                  <SpaceBetween size="m">
                    <Toggle
                      checked={activeRepo.imageTagMutability === "IMMUTABLE"}
                      disabled={busy}
                      onChange={({ detail }) =>
                        run("Updated tag mutability", () =>
                          awsJson(
                            "ecr",
                            TARGET,
                            "PutImageTagMutability",
                            { repositoryName: activeRepo.repositoryName, imageTagMutability: detail.checked ? "IMMUTABLE" : "MUTABLE" },
                            "1.1",
                            activeRegion,
                          ),
                        )
                      }
                    >
                      Immutable image tags
                    </Toggle>
                    <Toggle
                      checked={Boolean(activeRepo.imageScanningConfiguration?.scanOnPush)}
                      disabled={busy}
                      onChange={({ detail }) =>
                        run("Updated scan configuration", () =>
                          awsJson(
                            "ecr",
                            TARGET,
                            "PutImageScanningConfiguration",
                            { repositoryName: activeRepo.repositoryName, imageScanningConfiguration: { scanOnPush: detail.checked } },
                            "1.1",
                            activeRegion,
                          ),
                        )
                      }
                    >
                      Scan on push
                    </Toggle>
                  </SpaceBetween>
                ),
              },
              {
                id: "tags",
                label: `Tags (${activeTags.length})`,
                content: (
                  <SpaceBetween size="m">
                    <ColumnLayout columns={3}>
                      <Input ariaLabel="Tag key" value={tagKey} onChange={({ detail }) => setTagKey(detail.value)} placeholder="Key" />
                      <Input ariaLabel="Tag value" value={tagVal} onChange={({ detail }) => setTagVal(detail.value)} placeholder="Value" />
                      <Button
                        disabled={!tagKey.trim()}
                        loading={busy}
                        onClick={() =>
                          run("Added tag", async () => {
                            await awsJson("ecr", TARGET, "TagResource", { resourceArn: activeRepo.repositoryArn, tags: [{ Key: tagKey.trim(), Value: tagVal }] }, "1.1", activeRegion);
                            setTagKey("");
                            setTagVal("");
                          })
                        }
                      >
                        Add tag
                      </Button>
                    </ColumnLayout>
                    <Table
                      variant="embedded"
                      items={activeTags.map(([k, v]) => ({ key: k, value: v }))}
                      columnDefinitions={[
                        { id: "k", header: "Key", cell: (t) => t.key },
                        { id: "v", header: "Value", cell: (t) => t.value },
                        {
                          id: "rm",
                          header: "Action",
                          cell: (t) => (
                            <Button
                              variant="inline-link"
                              disabled={busy}
                              onClick={() =>
                                run("Removed tag", () =>
                                  awsJson("ecr", TARGET, "UntagResource", { resourceArn: activeRepo.repositoryArn, tagKeys: [t.key] }, "1.1", activeRegion),
                                )
                              }
                            >
                              Remove
                            </Button>
                          ),
                        },
                      ]}
                      empty={<Box color="text-body-secondary">No tags.</Box>}
                    />
                  </SpaceBetween>
                ),
              },
            ]}
          />
        </Container>
      )}

      <AwsConfirmDeleteModal
        visible={deleteTargets !== null}
        title={`Delete repositor${(deleteTargets?.length ?? 0) === 1 ? "y" : "ies"}`}
        resourceType="repository"
        resourceNames={(deleteTargets ?? []).map((r) => r.repositoryName)}
        confirmWord={(deleteTargets?.length ?? 0) === 1 ? deleteTargets![0].repositoryName : "delete"}
        loading={busy}
        warningMessage={
          <SpaceBetween size="s">
            <Box>Deleting a repository cannot be undone.</Box>
            <Checkbox checked={forceDelete} onChange={({ detail }) => setForceDelete(detail.checked)}>
              Force delete repository including all images
            </Checkbox>
          </SpaceBetween>
        }
        onDismiss={() => setDeleteTargets(null)}
        onConfirm={() => {
          const items = deleteTargets ?? [];
          if (items.length === 0) return;
          void run(`Deleted ${items.length} repository(ies)`, async () => {
            for (const r of items) {
              await awsJson("ecr", TARGET, "DeleteRepository", { repositoryName: r.repositoryName, force: forceDelete }, "1.1", activeRegion);
            }
            repoCol.setSelectedItems([]);
            setDeleteTargets(null);
          });
        }}
      />

      <Modal
        visible={pushOpen}
        onDismiss={() => setPushOpen(false)}
        closeAriaLabel="Close modal"
        header={`Push commands for ${activeRepo?.repositoryName ?? ""}`}
        size="large"
      >
        <Tabs
          tabs={[
            {
              id: "linux",
              label: "macOS / Linux",
              content: (
                <SpaceBetween size="m">
                  {linuxSteps.map((s) => (
                    <SpaceBetween key={s.title} size="xs">
                      <Box variant="strong">{s.title}</Box>
                      <pre className="aws-mono" style={codeBlockStyle}>{s.cmd}</pre>
                      <CopyToClipboard textToCopy={s.cmd} copyButtonText="Copy" copySuccessText="Copied" copyErrorText="Failed" variant="inline" />
                    </SpaceBetween>
                  ))}
                  <CopyToClipboard textToCopy={pushCommands} copyButtonText="Copy all commands" copySuccessText="Copied" copyErrorText="Failed" />
                </SpaceBetween>
              ),
            },
            {
              id: "windows",
              label: "Windows (PowerShell)",
              content: (
                <SpaceBetween size="m">
                  {winSteps.map((s) => (
                    <SpaceBetween key={s.title} size="xs">
                      <Box variant="strong">{s.title}</Box>
                      <pre className="aws-mono" style={codeBlockStyle}>{s.cmd}</pre>
                      <CopyToClipboard textToCopy={s.cmd} copyButtonText="Copy" copySuccessText="Copied" copyErrorText="Failed" variant="inline" />
                    </SpaceBetween>
                  ))}
                  <CopyToClipboard textToCopy={winPushCommands} copyButtonText="Copy all commands" copySuccessText="Copied" copyErrorText="Failed" />
                </SpaceBetween>
              ),
            },
          ]}
        />
      </Modal>

      <ExpandableSection
        headerText="Registry settings (Scanning & Pull-through cache)"
        variant="container"
        expanded={regSettingsOpen}
        onChange={({ detail }) => setRegSettingsOpen(detail.expanded)}
      >
        <SpaceBetween size="l">
          <Container header={<Header variant="h3">Scanning configuration</Header>}>
            <SpaceBetween direction="horizontal" size="m" alignItems="end">
              <FormField label="Registry scan type">
                <Select
                  selectedOption={{ value: scanTypeDraft, label: scanTypeDraft === "ENHANCED" ? "Enhanced scanning" : "Basic scanning" }}
                  onChange={({ detail }) => setScanTypeDraft(detail.selectedOption.value === "ENHANCED" ? "ENHANCED" : "BASIC")}
                  options={[
                    { value: "BASIC", label: "Basic scanning" },
                    { value: "ENHANCED", label: "Enhanced scanning" },
                  ]}
                />
              </FormField>
              <Button
                variant="primary"
                loading={busy || regScanQ.isFetching}
                onClick={() =>
                  void run("Updated registry scanning configuration", async () => {
                    await awsJson("ecr", TARGET, "PutRegistryScanningConfiguration", { scanType: scanTypeDraft, rules: [] }, "1.1", activeRegion);
                    await regScanQ.refetch();
                  })
                }
              >
                Save scanning config
              </Button>
            </SpaceBetween>
          </Container>

          <Container header={<Header variant="h3" counter={`(${ptcQ.data?.length ?? 0})`}>Pull-through cache rules</Header>}>
            <SpaceBetween size="m">
              <ColumnLayout columns={3}>
                <FormField label="Repository prefix">
                  <Input value={ptcPrefix} onChange={({ detail }) => setPtcPrefix(detail.value)} placeholder="ecr-public" />
                </FormField>
                <FormField label="Upstream registry URL">
                  <Input value={ptcUpstream} onChange={({ detail }) => setPtcUpstream(detail.value)} placeholder="public.ecr.aws" />
                </FormField>
                <Box margin={{ top: "l" }}>
                  <Button
                    disabled={!ptcPrefix.trim() || !ptcUpstream.trim()}
                    loading={busy}
                    onClick={() =>
                      void run("Created pull-through cache rule", async () => {
                        await awsJson("ecr", TARGET, "CreatePullThroughCacheRule", {
                          ecrRepositoryPrefix: ptcPrefix.trim(),
                          upstreamRegistryUrl: ptcUpstream.trim(),
                        }, "1.1", activeRegion);
                        setPtcPrefix("");
                        await ptcQ.refetch();
                      })
                    }
                  >
                    Add rule
                  </Button>
                </Box>
              </ColumnLayout>
              <Table
                variant="embedded"
                loading={ptcQ.isFetching}
                items={ptcQ.data ?? []}
                trackBy="ecrRepositoryPrefix"
                columnDefinitions={[
                  { id: "prefix", header: "ECR prefix", cell: (r) => <span className="aws-mono">{r.ecrRepositoryPrefix}</span> },
                  { id: "upstream", header: "Upstream registry", cell: (r) => <span className="aws-mono">{r.upstreamRegistryUrl}</span> },
                  {
                    id: "act",
                    header: "Action",
                    cell: (r) => (
                      <Button
                        onClick={() =>
                          void run("Deleted pull-through cache rule", async () => {
                            await awsJson("ecr", TARGET, "DeletePullThroughCacheRule", { ecrRepositoryPrefix: r.ecrRepositoryPrefix }, "1.1", activeRegion);
                            await ptcQ.refetch();
                          })
                        }
                      >
                        Delete
                      </Button>
                    ),
                  },
                ]}
                empty={<Box textAlign="center">No pull-through cache rules configured.</Box>}
              />
            </SpaceBetween>
          </Container>
        </SpaceBetween>
      </ExpandableSection>
    </SpaceBetween>
  );
}
