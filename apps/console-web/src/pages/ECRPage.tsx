import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Checkbox from "@cloudscape-design/components/checkbox";
import Container from "@cloudscape-design/components/container";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import { fetchECROverview, type ECRImage, type ECRRepository } from "../api";
import { awsJson } from "../awsClient";
import { ResourceLabel, useResourceCollection } from "../components/ResourceTable";
import { useConsole } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

const TARGET = "AmazonEC2ContainerRegistry_V20150921";

function fmtBytes(n: number): string {
  if (!n) return "0 B";
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / (1024 * 1024)).toFixed(2)} MB`;
}

export function ECRPage() {
  const qc = useQueryClient();
  const { activeRegion, notifySuccess, notifyError } = useConsole();
  const { data, isLoading, refetch } = useQuery({
    queryKey: ["ecr-overview", activeRegion],
    queryFn: () => fetchECROverview(activeRegion),
  });

  const [selected, setSelected] = useState<ECRRepository[]>([]);
  useEffect(() => {
    setSelected([]);
  }, [activeRegion]);
  const [createOpen, setCreateOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [pushOpen, setPushOpen] = useState(false);
  const [repoName, setRepoName] = useState("");
  const [mutability, setMutability] = useState("MUTABLE");
  const [forceDelete, setForceDelete] = useState(true);
  const [policyDraft, setPolicyDraft] = useState("");
  const [busy, setBusy] = useState(false);

  const repos = data?.repositories ?? [];
  const repoCol = useResourceCollection({
    items: repos,
    filterText: (r) => `${r.repositoryName} ${r.repositoryUri} ${r.imageTagMutability}`,
  });
  const endpoint = data?.registry_endpoint || "127.0.0.1:5000";
  const activeRepo = selected[0] ?? null;
  const activeImages: ECRImage[] = activeRepo ? data?.images?.[activeRepo.repositoryName] ?? [] : [];
  const activePolicy = activeRepo ? data?.policies?.[activeRepo.repositoryName] ?? "" : "";

  const refresh = () => qc.invalidateQueries({ queryKey: ["ecr-overview"] });

  const handleCreate = async () => {
    setBusy(true);
    try {
      await awsJson("ecr", TARGET, "CreateRepository", {
        repositoryName: repoName.trim(),
        imageTagMutability: mutability,
      }, "1.1", activeRegion);
      notifySuccess(`Created repository ${repoName.trim()}`);
      setRepoName("");
      setCreateOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateRepository failed", String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    if (!activeRepo) return;
    setBusy(true);
    try {
      await awsJson("ecr", TARGET, "DeleteRepository", {
        repositoryName: activeRepo.repositoryName,
        force: forceDelete,
      }, "1.1", activeRegion);
      notifySuccess(`Deleted repository ${activeRepo.repositoryName}`);
      setSelected([]);
      setDeleteOpen(false);
      await refresh();
    } catch (e) {
      notifyError("DeleteRepository failed", String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteImage = async (img: ECRImage) => {
    if (!activeRepo) return;
    try {
      await awsJson("ecr", TARGET, "BatchDeleteImage", {
        repositoryName: activeRepo.repositoryName,
        imageIds: [{ imageDigest: img.imageDigest }],
      }, "1.1", activeRegion);
      notifySuccess(`Deleted image ${img.imageDigest.slice(0, 19)}`);
      await refresh();
    } catch (e) {
      notifyError("BatchDeleteImage failed", String(e));
    }
  };

  const handleSavePolicy = async () => {
    if (!activeRepo) return;
    if (!policyDraft.trim()) {
      notifyError("SetRepositoryPolicy failed", "Policy JSON is required");
      return;
    }
    setBusy(true);
    try {
      await awsJson("ecr", TARGET, "SetRepositoryPolicy", {
        repositoryName: activeRepo.repositoryName,
        policyText: policyDraft.trim(),
      }, "1.1", activeRegion);
      notifySuccess("Saved repository policy");
      await refresh();
    } catch (e) {
      notifyError("SetRepositoryPolicy failed", String(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDeletePolicy = async () => {
    if (!activeRepo) return;
    setBusy(true);
    try {
      await awsJson("ecr", TARGET, "DeleteRepositoryPolicy", {
        repositoryName: activeRepo.repositoryName,
      }, "1.1", activeRegion);
      setPolicyDraft("");
      notifySuccess("Deleted repository policy");
      await refresh();
    } catch (e) {
      notifyError("DeleteRepositoryPolicy failed", String(e));
    } finally {
      setBusy(false);
    }
  };

  const pushCommands = activeRepo
    ? [
        `aws --endpoint-url http://127.0.0.1:4566 ecr get-login-password --region ${activeRegion} | docker login --username AWS --password-stdin ${endpoint}`,
        `docker tag my-image:latest ${activeRepo.repositoryUri}:latest`,
        `docker push ${activeRepo.repositoryUri}:latest`,
      ].join("\n")
    : "";

  return (
    <SpaceBetween size="l">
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
                <Button variant="primary" onClick={() => setCreateOpen(true)}>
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
        selectedItems={selected}
        onSelectionChange={({ detail }) => {
          const item = detail.selectedItems[0];
          setSelected(detail.selectedItems);
          setPolicyDraft(item ? data?.policies?.[item.repositoryName] ?? "" : "");
        }}
        columnDefinitions={[
          { id: "name", header: "Repository name", cell: (r) => <ResourceLabel type="repository" name={r.repositoryName} /> },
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
                    items={activeImages}
                    columnDefinitions={[
                      { id: "tags", header: "Image tag", cell: (i) => i.imageTags?.join(", ") || "<untagged>" },
                      {
                        id: "digest",
                        header: "Digest",
                        cell: (i) => <span className="aws-mono">{i.imageDigest.slice(0, 23)}…</span>,
                      },
                      { id: "size", header: "Size", cell: (i) => fmtBytes(i.imageSizeInBytes) },
                      {
                        id: "pushed",
                        header: "Pushed at",
                        cell: (i) => (i.imagePushedAt ? new Date(i.imagePushedAt * 1000).toLocaleString() : "-"),
                      },
                      {
                        id: "act",
                        header: "Action",
                        cell: (i) => <Button onClick={() => handleDeleteImage(i)}>Delete</Button>,
                      },
                    ]}
                    empty={<Box color="text-body-secondary">No images pushed yet.</Box>}
                  />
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
                        value={policyDraft}
                        onChange={({ detail }) => setPolicyDraft(detail.value)}
                        placeholder='{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"ecr:BatchGetImage","Resource":"*"}]}'
                      />
                    </FormField>
                    <SpaceBetween direction="horizontal" size="xs">
                      <Button variant="primary" loading={busy} onClick={handleSavePolicy}>
                        Save policy
                      </Button>
                      <Button disabled={!activePolicy} loading={busy} onClick={handleDeletePolicy}>
                        Delete policy
                      </Button>
                    </SpaceBetween>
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
              <Button variant="primary" loading={busy} disabled={!repoName.trim()} onClick={handleCreate}>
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
              <Button variant="primary" loading={busy} onClick={handleDelete}>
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
