import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Checkbox from "@cloudscape-design/components/checkbox";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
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
import Toggle from "@cloudscape-design/components/toggle";
import { fetchECROverview, type ECRImage, type ECRRepository } from "../api";
import { awsJson } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole } from "../context/ConsoleContext";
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
  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ["ecr-overview", activeRegion],
    queryFn: () => fetchECROverview(activeRegion),
  });

  const [selectedName, setSelectedName] = useState<string | null>(null);
  const [selectedDigest, setSelectedDigest] = useState<string | null>(null);
  const [scanFindings, setScanFindings] = useState<ScanFinding[]>([]);
  const [scanStatus, setScanStatus] = useState<string>("");
  const [scanError, setScanError] = useState<string>("");
  const lastSplitDigestRef = useRef<string | null>(null);
  const selectedDigestRef = useRef<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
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

  const repos = data?.repositories ?? [];
  const repoCol = useResourceCollection({
    items: repos,
    filterText: (r) => `${r.repositoryName} ${r.repositoryUri} ${r.imageTagMutability}`,
    resetKey: activeRegion,
  });
  const endpoint = data?.registry_endpoint || "127.0.0.1:5000";
  const activeRepo: ECRRepository | null = selectedName ? repos.find((r) => r.repositoryName === selectedName) ?? null : null;
  const activeImages: ECRImage[] = activeRepo ? data?.images?.[activeRepo.repositoryName] ?? [] : [];
  const activePolicy = activeRepo ? data?.policies?.[activeRepo.repositoryName] ?? "" : "";
  const activeLifecycle = activeRepo ? data?.lifecycle_policies?.[activeRepo.repositoryName] ?? "" : "";
  const activeTags = activeRepo ? Object.entries(data?.tags?.[activeRepo.repositoryName] ?? {}) : [];
  const activeImage = activeRepo && selectedDigest ? activeImages.find((i) => i.imageDigest === selectedDigest) ?? null : null;
  selectedDigestRef.current = activeImage?.imageDigest ?? null;

  useEffect(() => {
    setSelectedName(null);
    setSelectedDigest(null);
    setHydratedRepo(null);
    setTagKey("");
    setTagVal("");
    setScanError("");
    lastSplitDigestRef.current = null;
    clearSplitPanel();
  }, [activeRegion, clearSplitPanel]);

  useEffect(() => {
    if (selectedName && repos.length > 0 && !repos.some((r) => r.repositoryName === selectedName)) {
      setSelectedName(null);
      setSelectedDigest(null);
      setHydratedRepo(null);
    }
  }, [repos, selectedName]);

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
              { label: "Digest", value: <span className="aws-mono" style={{ overflowWrap: "anywhere" }}>{activeImage.imageDigest}</span> },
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

  const pushCommands = activeRepo
    ? [
        `aws --endpoint-url http://127.0.0.1:4566 ecr get-login-password --region ${activeRegion} | docker login --username AWS --password-stdin ${endpoint}`,
        `docker build -t ${activeRepo.repositoryName}:latest .`,
        `docker tag ${activeRepo.repositoryName}:latest ${activeRepo.repositoryUri}:latest`,
        `docker push ${activeRepo.repositoryUri}:latest`,
      ].join("\n")
    : "";

  return (
    <SpaceBetween size="l">
      <AccessDeniedAlert error={error} errors={data?.errors} />
      <Table
        header={
          <Header
            variant="h1"
            counter={`(${repoCol.filteredItems.length}/${repos.length})`}
            description={`Local OCI v2 container registry at ${endpoint}`}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => refetch()} />
                <Button disabled={!activeRepo} onClick={() => setPushOpen(true)}>
                  View push commands
                </Button>
                <Button disabled={!activeRepo} onClick={() => setDeleteOpen(true)}>
                  Delete
                </Button>
                <Button variant="primary" onClick={() => { setRepoName(""); setMutability("MUTABLE"); setScanOnPushCreate(false); setCreateOpen(true); }}>
                  Create repository
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="ecr" size="md" /><span>Repositories</span></span>
          </Header>
        }
        loading={isLoading}
        filter={repoCol.filterControl("Filter repositories")}
        pagination={repoCol.paginationControl()}
        preferences={repoCol.preferencesControl()}
        items={repoCol.pageItems}
        selectionType="single"
        selectedItems={activeRepo ? [activeRepo] : []}
        onSelectionChange={({ detail }) => setSelectedName(detail.selectedItems[0]?.repositoryName || null)}
        trackBy="repositoryName"
        columnDefinitions={[
          { id: "name", header: "Repository name", cell: (r) => <ResourceLabel type="repository"><Link onFollow={() => setSelectedName(r.repositoryName)}>{r.repositoryName}</Link></ResourceLabel> },
          {
            id: "uri",
            header: "URI",
            cell: (r) => (
              <CopyToClipboard
                textToCopy={r.repositoryUri}
                copyButtonText={r.repositoryUri}
                copySuccessText="Copied URI"
                copyErrorText="Failed"
                variant="inline"
              />
            ),
          },
          { id: "mut", header: "Tag mutability", cell: (r) => r.imageTagMutability || "MUTABLE" },
          { id: "scan", header: "Scan on push", cell: (r) => r.imageScanningConfiguration?.scanOnPush ? "Enabled" : "Disabled" },
          { id: "imgs", header: "Images", cell: (r) => (data?.images?.[r.repositoryName] ?? []).length },
          {
            id: "created",
            header: "Created at",
            cell: (r) => (r.createdAt ? new Date(r.createdAt * 1000).toLocaleString() : "-"),
          },
        ]}
        empty={
          <Box textAlign="center" color="inherit">
            <b>No repositories</b>
            <Box variant="p" color="text-body-secondary">
              Create a private repository to push and pull Docker images locally.
            </Box>
          </Box>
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

      <Modal
        visible={createOpen}
        onDismiss={() => setCreateOpen(false)}
        header="Create repository"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                disabled={!repoName.trim()}
                onClick={() =>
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
              >
                Create repository
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Repository name" description="Example: demo/web">
            <Input value={repoName} onChange={({ detail }) => setRepoName(detail.value)} />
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
          <Checkbox checked={scanOnPushCreate} onChange={({ detail }) => setScanOnPushCreate(detail.checked)}>
            Scan on push
          </Checkbox>
        </SpaceBetween>
      </Modal>

      <Modal
        visible={deleteOpen}
        onDismiss={() => setDeleteOpen(false)}
        header={`Delete ${activeRepo?.repositoryName ?? ""}`}
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setDeleteOpen(false)}>Cancel</Button>
              <Button
                variant="primary"
                loading={busy}
                onClick={() =>
                  activeRepo &&
                  run(`Deleted repository ${activeRepo.repositoryName}`, async () => {
                    await awsJson("ecr", TARGET, "DeleteRepository", { repositoryName: activeRepo.repositoryName, force: forceDelete }, "1.1", activeRegion);
                    setSelectedName(null);
                    setDeleteOpen(false);
                  })
                }
              >
                Delete
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <Checkbox checked={forceDelete} onChange={({ detail }) => setForceDelete(detail.checked)}>
          Force delete repository including all images
        </Checkbox>
      </Modal>

      <Modal
        visible={pushOpen}
        onDismiss={() => setPushOpen(false)}
        header={`Push commands for ${activeRepo?.repositoryName ?? ""}`}
        size="large"
      >
        <SpaceBetween size="m">
          <pre
            className="aws-mono"
            style={{ margin: 0, padding: 12, background: "rgba(15,20,26,0.06)", borderRadius: 6, whiteSpace: "pre-wrap" }}
          >
            {pushCommands}
          </pre>
          <CopyToClipboard
            textToCopy={pushCommands}
            copyButtonText="Copy commands"
            copySuccessText="Copied"
            copyErrorText="Failed"
          />
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
