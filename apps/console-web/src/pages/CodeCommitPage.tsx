import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import {
  fetchCodeCommitFile,
  fetchCodeCommitOverview,
  fetchCodeCommitRepo,
  type CodeCommitRepo,
} from "../api";
import { awsJson, utf8ToBase64 } from "../awsClient";
import { useAwsCollection, type AwsColumnDef } from "../components/AwsCollection";
import { ResourceLabel } from "../components/ResourceTable";
import { AwsConfirmDeleteModal } from "../components/aws/AwsConfirmDeleteModal";
import { AwsCopyableValue } from "../components/aws/AwsCopyableValue";
import { AwsCreatePage } from "../components/aws/AwsCreatePage";
import { AwsInfoLink } from "../components/aws/AwsInfoLink";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

export function CodeCommitPage() {
  useLayoutContentType("table");
  const { activeRegion, setSplitPanel, clearSplitPanel, splitPanelOpen } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();

  const q = useQuery({
    queryKey: ["codecommit-overview", activeRegion],
    queryFn: () => fetchCodeCommitOverview(activeRegion),
  });
  const repos = q.data?.repositories ?? [];

  const [selectedRepoName, setSelectedRepoName] = useState<string | null>(null);
  const [branch, setBranch] = useState<string>("");
  const [folderPath, setFolderPath] = useState<string>("/");
  const [selectedFilePath, setSelectedFilePath] = useState<string | null>(null);
  const [panelOpenNonce, setPanelOpenNonce] = useState(0);
  const [deleteModal, setDeleteModal] = useState<CodeCommitRepo[] | null>(null);
  const splitOpenRef = useRef(splitPanelOpen);
  splitOpenRef.current = splitPanelOpen;

  const openRepo = (r: CodeCommitRepo) => {
    setSelectedRepoName(r.repositoryName);
    setBranch("");
    setFolderPath("/");
    setSelectedFilePath(null);
    setPanelOpenNonce((n) => n + 1);
  };

  const repoColumns = useMemo<AwsColumnDef<CodeCommitRepo>[]>(
    () => [
      {
        id: "name",
        header: "Repository name",
        alwaysVisible: true,
        sortValue: (r) => r.repositoryName,
        cell: (r) => (
          <Link
            href={`#codecommit/repositories/${encodeURIComponent(r.repositoryName)}`}
            onFollow={(e) => {
              e.preventDefault();
              openRepo(r);
              col.setSelectedItems([r]);
            }}
          >
            <ResourceLabel type="git-repo" name={r.repositoryName} />
          </Link>
        ),
      },
      {
        id: "desc",
        header: "Description",
        sortValue: (r) => r.repositoryDescription || "",
        cell: (r) => r.repositoryDescription || "—",
      },
      {
        id: "branch",
        header: "Default branch",
        sortValue: (r) => r.defaultBranch || "",
        cell: (r) => r.defaultBranch || "—",
      },
      {
        id: "clone",
        header: "HTTPS clone URL",
        sortValue: (r) => r.cloneUrlHttp || "",
        cell: (r) =>
          r.cloneUrlHttp ? (
            <AwsCopyableValue value={r.cloneUrlHttp} copyLabel="HTTPS clone URL" />
          ) : (
            "—"
          ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [],
  );

  const col = useAwsCollection<CodeCommitRepo>({
    items: repos,
    columnDefinitions: repoColumns,
    trackBy: "repositoryName",
    storageKey: "codecommit.repos",
    selectionType: "multi",
    filterMode: "property",
    stickyHeader: false,
    filteringPlaceholder: "Filter repositories",
    defaultSortingColumnId: "name",
    filteringProperties: [
      { key: "name", propertyLabel: "Repository name", getValue: (r) => r.repositoryName },
      { key: "desc", propertyLabel: "Description", getValue: (r) => r.repositoryDescription },
      { key: "branch", propertyLabel: "Default branch", getValue: (r) => r.defaultBranch },
      { key: "clone", propertyLabel: "HTTPS clone URL", getValue: (r) => r.cloneUrlHttp },
    ],
    emptyTitle: "No repositories",
    emptySubtitle: "No CodeCommit repositories found.",
    resetKey: activeRegion,
    loading: q.isLoading,
    tableLabel: "CodeCommit repositories",
  });

  const repoDetailQ = useQuery({
    queryKey: ["codecommit-repo", activeRegion, selectedRepoName, branch, folderPath],
    queryFn: () => fetchCodeCommitRepo(selectedRepoName!, branch || undefined, folderPath, activeRegion),
    enabled: Boolean(selectedRepoName),
  });
  const activeBranch = repoDetailQ.data?.active_branch || branch || "main";
  const headCommitId = repoDetailQ.data?.commit?.commitId || "";

  const fileQ = useQuery({
    queryKey: ["codecommit-file", activeRegion, selectedRepoName, selectedFilePath, headCommitId],
    queryFn: () => fetchCodeCommitFile(selectedRepoName!, selectedFilePath!, headCommitId || undefined, activeRegion),
    enabled: Boolean(selectedRepoName && selectedFilePath),
  });

  // Modals
  const [createOpen, setCreateOpen] = useState(false);
  const [repoName, setRepoName] = useState("");
  const [repoDesc, setRepoDesc] = useState("");

  const [branchOpen, setBranchOpen] = useState(false);
  const [newBranch, setNewBranch] = useState("");

  const [fileOpen, setFileOpen] = useState(false);
  const [commitPath, setCommitPath] = useState("README.md");
  const [commitContent, setCommitContent] = useState("# Hello AWS Arena\n");
  const [commitMsg, setCommitMsg] = useState("Update file from console");
  const [commitBranch, setCommitBranch] = useState("main");
  const [busy, setBusy] = useState(false);

  const refresh = () => {
    qc.invalidateQueries({ queryKey: ["codecommit-overview"] });
    qc.invalidateQueries({ queryKey: ["codecommit-repo"] });
    qc.invalidateQueries({ queryKey: ["codecommit-file"] });
  };

  const selectedRepo: CodeCommitRepo | undefined = selectedRepoName
    ? repos.find((r) => r.repositoryName === selectedRepoName)
    : undefined;

  useEffect(() => {
    if (!selectedRepo) {
      clearSplitPanel();
      return;
    }
    const detail = repoDetailQ.data;
    const branches = detail?.branches ?? [];
    const subFolders = detail?.folder?.subFolders ?? [];
    const files = detail?.folder?.files ?? [];

    const entries = [
      ...subFolders.map((f) => ({ kind: "folder" as const, name: f.relativePath, path: f.absolutePath })),
      ...files.map((f) => ({ kind: "file" as const, name: f.relativePath, path: f.absolutePath })),
    ];

    setSplitPanel({
      header: selectedRepo.repositoryName,
      open: splitOpenRef.current || panelOpenNonce > 0,
      content: (
        <SpaceBetween size="m">
          {repoDetailQ.isError && (
            <Alert type="error">Failed to load repository details: {(repoDetailQ.error as Error)?.message}</Alert>
          )}
          {repoDetailQ.data?.errors && Object.keys(repoDetailQ.data.errors).length > 0 && (
            <Alert type="warning" header="Some CodeCommit detail calls returned errors">
              {Object.entries(repoDetailQ.data.errors).map(([k, v]) => (
                <div key={k}>
                  <strong>{k}:</strong> {v}
                </div>
              ))}
            </Alert>
          )}
          <KeyValuePairs
            columns={2}
            items={[
              { label: "ARN", value: selectedRepo.Arn ? <AwsCopyableValue value={selectedRepo.Arn} copyLabel="ARN" /> : "—" },
              { label: "Clone URL (HTTPS)", value: selectedRepo.cloneUrlHttp ? <AwsCopyableValue value={selectedRepo.cloneUrlHttp} copyLabel="HTTPS clone URL" /> : "—" },
              { label: "Default branch", value: selectedRepo.defaultBranch || activeBranch || "—" },
              { label: "Head commit", value: headCommitId ? headCommitId.slice(0, 10) : "Empty repository" },
            ]}
          />
          <SpaceBetween direction="horizontal" size="xs">
            <Select
              selectedOption={{ value: activeBranch, label: activeBranch || "main" }}
              onChange={({ detail }) => {
                setBranch(detail.selectedOption.value || "");
                setFolderPath("/");
                setSelectedFilePath(null);
              }}
              options={
                branches.length > 0
                  ? branches.map((b) => ({ value: b, label: b }))
                  : [{ value: "main", label: "main (initial)" }]
              }
            />
            <Button
              disabled={!headCommitId}
              onClick={() => {
                setNewBranch("");
                setBranchOpen(true);
              }}
            >
              Create branch
            </Button>
            <Button
              variant="primary"
              onClick={() => {
                setCommitBranch(activeBranch || "main");
                setCommitPath("README.md");
                setCommitContent("# Hello AWS Arena\n");
                setCommitMsg("Add file from console");
                setFileOpen(true);
              }}
            >
              Commit file
            </Button>
            {folderPath !== "/" && (
              <Button onClick={() => setFolderPath("/")}>Root /</Button>
            )}
          </SpaceBetween>

          <Table
            variant="embedded"
            loading={repoDetailQ.isLoading}
            header={<Header counter={`(${entries.length})`}>Files in {folderPath}</Header>}
            items={entries}
            columnDefinitions={[
              {
                id: "name",
                header: "Name",
                cell: (it) =>
                  it.kind === "folder" ? (
                    <Button
                      variant="inline-link"
                      onClick={() => {
                        setFolderPath(it.path.startsWith("/") ? it.path : `/${it.path}`);
                        setSelectedFilePath(null);
                      }}
                    >
                      📁 {it.name}
                    </Button>
                  ) : (
                    <Button variant="inline-link" onClick={() => setSelectedFilePath(it.path)}>
                      {it.name}
                    </Button>
                  ),
              },
              { id: "type", header: "Type", cell: (it) => it.kind },
              {
                id: "actions",
                header: "Actions",
                cell: (it) =>
                  it.kind === "file" ? (
                    <Button variant="inline-link" disabled={busy || !headCommitId} onClick={() => handleDeleteFile(it.path)}>
                      Delete
                    </Button>
                  ) : (
                    "—"
                  ),
              },
            ]}
            empty={<Box color="text-body-secondary">No files in this folder.</Box>}
          />

          {selectedFilePath && (
            <SpaceBetween size="xs">
              <Header
                variant="h3"
                actions={
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button
                      onClick={() => {
                        setCommitBranch(activeBranch || "main");
                        setCommitPath(selectedFilePath);
                        setCommitContent(fileQ.data?.text ?? "");
                        setCommitMsg(`Update ${selectedFilePath}`);
                        setFileOpen(true);
                      }}
                    >
                      Edit file
                    </Button>
                    <Button
                      disabled={busy || !headCommitId}
                      onClick={() => {
                        const target = selectedFilePath;
                        setSelectedFilePath(null);
                        handleDeleteFile(target);
                      }}
                    >
                      Delete file
                    </Button>
                  </SpaceBetween>
                }
              >
                {selectedFilePath}
              </Header>
              {fileQ.isLoading ? (
                <Box color="text-body-secondary">Loading file...</Box>
              ) : fileQ.isError ? (
                <Alert type="error">Failed to load file: {(fileQ.error as Error)?.message}</Alert>
              ) : fileQ.data?.is_binary ? (
                <Alert type="info">Binary or large file cannot be previewed.</Alert>
              ) : (
                <Box variant="code">
                  <pre style={{ margin: 0, maxHeight: 280, overflow: "auto", whiteSpace: "pre-wrap" }}>
                    {fileQ.data?.text ?? ""}
                  </pre>
                </Box>
              )}
            </SpaceBetween>
          )}
        </SpaceBetween>
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedRepoName, repos, repoDetailQ.data, repoDetailQ.isLoading, repoDetailQ.isError, fileQ.data, fileQ.isLoading, fileQ.isError, selectedFilePath, folderPath, activeBranch, headCommitId, panelOpenNonce, busy, activeRegion]);

  const handleCreateRepo = async () => {
    setBusy(true);
    try {
      await awsJson("codecommit", "CodeCommit_20150413", "CreateRepository", {
        repositoryName: repoName.trim(),
        repositoryDescription: repoDesc.trim() || undefined,
      }, "1.1", activeRegion);
      notifySuccess(`Created repository ${repoName.trim()}`);
      setCreateOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateRepository failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteRepos = async (targets: CodeCommitRepo[]) => {
    setBusy(true);
    try {
      for (const r of targets) {
        await awsJson("codecommit", "CodeCommit_20150413", "DeleteRepository", {
          repositoryName: r.repositoryName,
        }, "1.1", activeRegion);
        if (selectedRepoName === r.repositoryName) setSelectedRepoName(null);
      }
      notifySuccess(`Deleted ${targets.length} repository(ies)`);
      col.setSelectedItems([]);
      setDeleteModal(null);
      await refresh();
    } catch (e) {
      notifyError("DeleteRepository failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleCreateBranch = async () => {
    if (!selectedRepoName || !headCommitId) return;
    setBusy(true);
    try {
      await awsJson("codecommit", "CodeCommit_20150413", "CreateBranch", {
        repositoryName: selectedRepoName,
        branchName: newBranch.trim(),
        commitId: headCommitId,
      }, "1.1", activeRegion);
      notifySuccess(`Created branch ${newBranch.trim()}`);
      setBranch(newBranch.trim());
      setBranchOpen(false);
      await refresh();
    } catch (e) {
      notifyError("CreateBranch failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handlePutFile = async () => {
    if (!selectedRepoName) return;
    setBusy(true);
    try {
      const targetBranch = commitBranch.trim() || "main";
      const payload: Record<string, string> = {
        repositoryName: selectedRepoName,
        branchName: targetBranch,
        fileContent: utf8ToBase64(commitContent),
        filePath: commitPath.trim(),
        commitMessage: commitMsg.trim() || "Update file",
        name: "AWS Arena Console",
        email: "console@aws-arena.local",
      };
      if (headCommitId && targetBranch === activeBranch) {
        payload.parentCommitId = headCommitId;
      } else {
        try {
          const br = await awsJson<{ branch?: { commitId?: string } }>(
            "codecommit",
            "CodeCommit_20150413",
            "GetBranch",
            { repositoryName: selectedRepoName, branchName: targetBranch },
            "1.1",
            activeRegion,
          );
          if (br.branch?.commitId) payload.parentCommitId = br.branch.commitId;
        } catch {
          // Brand-new branch has no parentCommitId yet.
        }
      }
      await awsJson("codecommit", "CodeCommit_20150413", "PutFile", payload, "1.1", activeRegion);
      notifySuccess(`Committed ${commitPath.trim()}`);
      setFileOpen(false);
      setSelectedFilePath(commitPath.trim());
      await refresh();
    } catch (e) {
      notifyError("PutFile failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteFile = async (path: string) => {
    if (!selectedRepoName || !headCommitId) return;
    setBusy(true);
    try {
      await awsJson("codecommit", "CodeCommit_20150413", "DeleteFile", {
        repositoryName: selectedRepoName,
        branchName: activeBranch,
        parentCommitId: headCommitId,
        filePath: path,
        commitMessage: `Delete ${path}`,
        name: "AWS Arena Console",
        email: "console@aws-arena.local",
      }, "1.1", activeRegion);
      notifySuccess(`Deleted ${path}`);
      if (selectedFilePath === path) setSelectedFilePath(null);
      await refresh();
    } catch (e) {
      notifyError("DeleteFile failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const errors = Object.entries(q.data?.errors ?? {});

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create repository"
        description="Create a private Git repository hosted in AWS CodeCommit."
        service="codecommit"
        view="repositories"
        iconId="codecommit"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!repoName.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreateRepo()}
      >
        <Container header={<Header variant="h2">Repository settings</Header>}>
          <SpaceBetween size="m">
            <FormField label="Repository name">
              <Input value={repoName} onChange={({ detail }) => setRepoName(detail.value)} placeholder="app-repo" />
            </FormField>
            <FormField label="Description - optional">
              <Input value={repoDesc} onChange={({ detail }) => setRepoDesc(detail.value)} />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {q.data?.truncated && <Alert type="warning">Results were truncated (max 25 repositories).</Alert>}
      {errors.length > 0 && (
        <Alert type="warning" header="Some CodeCommit API calls returned errors">
          {errors.map(([k, v]) => (
            <div key={k}>
              <strong>{k}:</strong> {v}
            </div>
          ))}
        </Alert>
      )}

      <Table
        {...col.tableProps}
        onSelectionChange={(e) => {
          col.tableProps.onSelectionChange?.(e);
          const sel = e.detail.selectedItems;
          if (sel.length === 1) {
            openRepo(sel[0]);
          } else {
            setSelectedRepoName(null);
          }
        }}
        header={
          <Header
            variant="awsui-h1-sticky"
            counter={col.headerCounter}
            info={<AwsInfoLink service="codecommit" view="repositories" ariaLabel="CodeCommit info" />}
            description="Managed Git repositories, branches, and file browser"
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh" onClick={() => refresh()} />
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  items={[
                    { id: "open", text: "Open file browser", disabled: col.selectedItems.length !== 1 },
                    {
                      id: "delete",
                      text: col.selectedItems.length > 1 ? `Delete (${col.selectedItems.length})` : "Delete",
                    },
                  ]}
                  onItemClick={({ detail }) => {
                    if (detail.id === "open" && col.selectedItems[0]) openRepo(col.selectedItems[0]);
                    if (detail.id === "delete") setDeleteModal(col.selectedItems);
                  }}
                >
                  Actions
                </ButtonDropdown>
                <Button
                  variant="primary"
                  onClick={() => {
                    setRepoName("");
                    setRepoDesc("");
                    setCreateOpen(true);
                  }}
                >
                  Create repository
                </Button>
              </SpaceBetween>
            }
          >
            <span style={{ display: "inline-flex", alignItems: "center", gap: 10 }}>
              <ServiceIcon id="codecommit" size="md" />
              AWS CodeCommit
            </span>
          </Header>
        }
      />

      {deleteModal !== null && (
        <AwsConfirmDeleteModal
          visible
          title={deleteModal.length === 1 ? "Delete repository" : "Delete repositories"}
          resourceType="repository"
          resourceNames={deleteModal.map((r) => r.repositoryName)}
          loading={busy}
          onDismiss={() => setDeleteModal(null)}
          onConfirm={() => void handleDeleteRepos(deleteModal)}
        />
      )}

      <Modal
        visible={branchOpen}
        onDismiss={() => setBranchOpen(false)}
        header="Create branch"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setBranchOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!newBranch.trim()} onClick={handleCreateBranch}>
                Create branch
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <FormField label="Branch name">
          <Input value={newBranch} onChange={({ detail }) => setNewBranch(detail.value)} placeholder="feature/demo" />
        </FormField>
      </Modal>

      <Modal
        visible={fileOpen}
        onDismiss={() => setFileOpen(false)}
        header="Commit file"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setFileOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} disabled={!commitPath.trim()} onClick={handlePutFile}>
                Commit changes
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Branch">
            <Input value={commitBranch} onChange={({ detail }) => setCommitBranch(detail.value)} />
          </FormField>
          <FormField label="File path">
            <Input value={commitPath} onChange={({ detail }) => setCommitPath(detail.value)} placeholder="README.md" />
          </FormField>
          <FormField label="Content">
            <Textarea value={commitContent} onChange={({ detail }) => setCommitContent(detail.value)} rows={8} />
          </FormField>
          <FormField label="Commit message">
            <Input value={commitMsg} onChange={({ detail }) => setCommitMsg(detail.value)} />
          </FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}
