import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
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
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface AppConfigApp { Id?: string; Name?: string; Description?: string; }
interface AppConfigEnv { Id?: string; Name?: string; State?: string; }
interface AppConfigProfile { Id?: string; Name?: string; Type?: string; LocationUri?: string; }
interface AppConfigVersion { VersionNumber?: number; ContentType?: string; }
interface AppConfigDeployment { DeploymentNumber?: number; ConfigurationProfileId?: string; ConfigurationVersion?: string; State?: string; PercentageComplete?: number; }

function AppDetailsPanel({ app, activeRegion }: { app: AppConfigApp; activeRegion: string }) {
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const appId = app.Id || "";
  const [envName, setEnvName] = useState("");
  const [profName, setProfName] = useState("");
  const [profType, setProfType] = useState("AWS.Freeform");
  const [selProfId, setSelProfId] = useState("");
  const [selEnvId, setSelEnvId] = useState("");
  const [versionBody, setVersionBody] = useState('{"featureEnabled": true}');
  const [deployVer, setDeployVer] = useState("1");
  const [polledPayload, setPolledPayload] = useState("");
  const [polledVer, setPolledVer] = useState("");
  const [busy, setBusy] = useState(false);

  const envsQ = useQuery({
    queryKey: ["appconfig", "envs", activeRegion, appId],
    queryFn: () => awsRest<{ Items?: AppConfigEnv[] }>("appconfig", "ListEnvironments", "GET", `/applications/${encodeURIComponent(appId)}/environments`, { region: activeRegion, parseJson: true }),
    enabled: !!appId,
  });
  const profsQ = useQuery({
    queryKey: ["appconfig", "profs", activeRegion, appId],
    queryFn: () => awsRest<{ Items?: AppConfigProfile[] }>("appconfig", "ListConfigurationProfiles", "GET", `/applications/${encodeURIComponent(appId)}/configurationprofiles`, { region: activeRegion, parseJson: true }),
    enabled: !!appId,
  });
  const envs = envsQ.data?.Items ?? [];
  const profs = profsQ.data?.Items ?? [];
  const effEnvId = selEnvId || envs[0]?.Id || "";
  const effProfId = selProfId || profs[0]?.Id || "";

  const versQ = useQuery({
    queryKey: ["appconfig", "vers", activeRegion, appId, effProfId],
    queryFn: () => awsRest<{ Items?: AppConfigVersion[] }>("appconfig", "ListHostedConfigurationVersions", "GET", `/applications/${encodeURIComponent(appId)}/configurationprofiles/${encodeURIComponent(effProfId)}/hostedconfigurationversions`, { region: activeRegion, parseJson: true }),
    enabled: !!appId && !!effProfId,
  });
  const depsQ = useQuery({
    queryKey: ["appconfig", "deps", activeRegion, appId, effEnvId],
    queryFn: () => awsRest<{ Items?: AppConfigDeployment[] }>("appconfig", "ListDeployments", "GET", `/applications/${encodeURIComponent(appId)}/environments/${encodeURIComponent(effEnvId)}/deployments`, { region: activeRegion, parseJson: true }),
    enabled: !!appId && !!effEnvId,
  });

  const vers = versQ.data?.Items ?? [];
  const deps = depsQ.data?.Items ?? [];
  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const createEnv = async () => {
    if (!envName.trim()) return;
    setBusy(true);
    try {
      await awsRest("appconfig", "CreateEnvironment", "POST", `/applications/${encodeURIComponent(appId)}/environments`, { region: activeRegion, body: { Name: envName.trim() }, parseJson: true });
      setEnvName("");
      notifySuccess("Created environment");
      await qc.invalidateQueries({ queryKey: ["appconfig", "envs", activeRegion, appId] });
    } catch (e) { notifyError("Create environment failed", errMsg(e)); } finally { setBusy(false); }
  };

  const deleteEnv = async (eid: string) => {
    try {
      await awsRest("appconfig", "DeleteEnvironment", "DELETE", `/applications/${encodeURIComponent(appId)}/environments/${encodeURIComponent(eid)}`, { region: activeRegion });
      await qc.invalidateQueries({ queryKey: ["appconfig", "envs", activeRegion, appId] });
    } catch (e) { notifyError("Delete environment failed", errMsg(e)); }
  };

  const createProf = async () => {
    if (!profName.trim()) return;
    setBusy(true);
    try {
      await awsRest("appconfig", "CreateConfigurationProfile", "POST", `/applications/${encodeURIComponent(appId)}/configurationprofiles`, { region: activeRegion, body: { Name: profName.trim(), LocationUri: "hosted", Type: profType }, parseJson: true });
      setProfName("");
      notifySuccess("Created configuration profile");
      await qc.invalidateQueries({ queryKey: ["appconfig", "profs", activeRegion, appId] });
    } catch (e) { notifyError("Create profile failed", errMsg(e)); } finally { setBusy(false); }
  };

  const uploadVersion = async () => {
    if (!effProfId) return;
    setBusy(true);
    try {
      await awsRest("appconfig", "CreateHostedConfigurationVersion", "POST", `/applications/${encodeURIComponent(appId)}/configurationprofiles/${encodeURIComponent(effProfId)}/hostedconfigurationversions`, {
        region: activeRegion, body: versionBody, headers: { "Content-Type": "application/json" },
      });
      notifySuccess("Created hosted configuration version");
      await qc.invalidateQueries({ queryKey: ["appconfig", "vers", activeRegion, appId, effProfId] });
    } catch (e) { notifyError("Create version failed", errMsg(e)); } finally { setBusy(false); }
  };

  const startDeploy = async () => {
    if (!effEnvId || !effProfId) return;
    setBusy(true);
    try {
      await awsRest("appconfig", "StartDeployment", "POST", `/applications/${encodeURIComponent(appId)}/environments/${encodeURIComponent(effEnvId)}/deployments`, {
        region: activeRegion,
        body: {
          DeploymentStrategyId: "AppConfig.AllAtOnce",
          ConfigurationProfileId: effProfId,
          ConfigurationVersion: deployVer || String(vers[0]?.VersionNumber || 1),
        },
        parseJson: true,
      });
      notifySuccess("Deployment completed");
      await qc.invalidateQueries({ queryKey: ["appconfig", "deps", activeRegion, appId, effEnvId] });
    } catch (e) { notifyError("Start deployment failed", errMsg(e)); } finally { setBusy(false); }
  };

  const stopDeploy = async (num: number) => {
    if (!effEnvId) return;
    try {
      await awsRest("appconfig", "StopDeployment", "DELETE", `/applications/${encodeURIComponent(appId)}/environments/${encodeURIComponent(effEnvId)}/deployments/${num}`, { region: activeRegion, parseJson: true });
      notifySuccess(`Rolled back deployment #${num}`);
      await qc.invalidateQueries({ queryKey: ["appconfig", "deps", activeRegion, appId, effEnvId] });
    } catch (e) { notifyError("Stop deployment failed", errMsg(e)); }
  };

  const testPoll = async () => {
    if (!effEnvId || !effProfId) return;
    setBusy(true);
    try {
      const sess = await awsRest<{ InitialConfigurationToken?: string }>("appconfigdata", "StartConfigurationSession", "POST", "/configurationsessions", {
        region: activeRegion,
        body: { ApplicationIdentifier: appId, EnvironmentIdentifier: effEnvId, ConfigurationProfileIdentifier: effProfId },
        parseJson: true,
      });
      if (sess.InitialConfigurationToken) {
        const raw = await awsRest<string>("appconfigdata", "GetLatestConfiguration", "GET", `/configuration?configuration_token=${encodeURIComponent(sess.InitialConfigurationToken)}`, { region: activeRegion });
        setPolledPayload(raw || "(empty — no active deployment)");
        setPolledVer("latest");
      }
    } catch (e) { notifyError("Poll failed", errMsg(e)); } finally { setBusy(false); }
  };

  const envOpts = envs.map((e) => ({ label: `${e.Name} (${e.Id})`, value: e.Id || "" }));
  const profOpts = profs.map((p) => ({ label: `${p.Name} (${p.Id})`, value: p.Id || "" }));

  return (
    <Tabs
      tabs={[
        {
          id: "overview",
          label: "Overview",
          content: (
            <KeyValuePairs
              columns={2}
              items={[
                { label: "Name", value: app.Name || "—" },
                { label: "ID", value: <AwsCopyableValue value={app.Id} copyLabel="Application ID" /> },
                { label: "Description", value: app.Description || "—" },
              ]}
            />
          ),
        },
        {
          id: "envs",
          label: `Environments (${envs.length})`,
          content: (
            <SpaceBetween size="s">
              <SpaceBetween direction="horizontal" size="xs">
                <Input value={envName} onChange={({ detail }) => setEnvName(detail.value)} placeholder="prod" />
                <Button loading={busy} onClick={() => void createEnv()}>Create environment</Button>
              </SpaceBetween>
              <Table
                variant="embedded"
                items={envs}
                columnDefinitions={[
                  { id: "name", header: "Name", cell: (e) => e.Name || "—" },
                  { id: "id", header: "ID", cell: (e) => e.Id || "—" },
                  { id: "state", header: "State", cell: (e) => <StatusIndicator type="success">{e.State || "READY"}</StatusIndicator> },
                  { id: "act", header: "", cell: (e) => e.Id ? <Button variant="inline-link" onClick={() => void deleteEnv(e.Id!)}>Delete</Button> : null },
                ]}
                empty={<Box>No environments</Box>}
              />
            </SpaceBetween>
          ),
        },
        {
          id: "profiles",
          label: `Profiles (${profs.length})`,
          content: (
            <SpaceBetween size="m">
              <SpaceBetween direction="horizontal" size="xs">
                <Input value={profName} onChange={({ detail }) => setProfName(detail.value)} placeholder="feature-flags" />
                <Select
                  selectedOption={{ label: profType, value: profType }}
                  onChange={({ detail }) => setProfType(detail.selectedOption.value || "AWS.Freeform")}
                  options={[{ label: "AWS.Freeform", value: "AWS.Freeform" }, { label: "AWS.AppConfig.FeatureFlags", value: "AWS.AppConfig.FeatureFlags" }]}
                />
                <Button loading={busy} onClick={() => void createProf()}>Create profile</Button>
              </SpaceBetween>
              {profs.length > 0 && (
                <SpaceBetween size="s">
                  <FormField label="Active profile">
                    <Select selectedOption={profOpts.find((o) => o.value === effProfId) ?? null} onChange={({ detail }) => setSelProfId(detail.selectedOption.value || "")} options={profOpts} />
                  </FormField>
                  <FormField label="New hosted configuration version (JSON)">
                    <Textarea rows={3} value={versionBody} onChange={({ detail }) => setVersionBody(detail.value)} />
                  </FormField>
                  <Button loading={busy} onClick={() => void uploadVersion()}>Upload version</Button>
                  <Box variant="small">Versions: {vers.map((v) => `v${v.VersionNumber}`).join(", ") || "none"}</Box>
                </SpaceBetween>
              )}
            </SpaceBetween>
          ),
        },
        {
          id: "deployments",
          label: `Deployments (${deps.length})`,
          content: (
            <SpaceBetween size="s">
              <SpaceBetween direction="horizontal" size="xs">
                <Select selectedOption={envOpts.find((o) => o.value === effEnvId) ?? null} onChange={({ detail }) => setSelEnvId(detail.selectedOption.value || "")} options={envOpts} placeholder="Environment" />
                <Select selectedOption={profOpts.find((o) => o.value === effProfId) ?? null} onChange={({ detail }) => setSelProfId(detail.selectedOption.value || "")} options={profOpts} placeholder="Profile" />
                <Input value={deployVer} onChange={({ detail }) => setDeployVer(detail.value)} placeholder="Version" />
                <Button variant="primary" loading={busy} disabled={!effEnvId || !effProfId} onClick={() => void startDeploy()}>Start deployment</Button>
              </SpaceBetween>
              <Table
                variant="embedded"
                items={deps}
                columnDefinitions={[
                  { id: "num", header: "#", cell: (d) => String(d.DeploymentNumber ?? 0) },
                  { id: "ver", header: "Version", cell: (d) => d.ConfigurationVersion || "—" },
                  { id: "state", header: "State", cell: (d) => <StatusIndicator type={d.State === "ROLLED_BACK" ? "warning" : "success"}>{d.State || "COMPLETE"}</StatusIndicator> },
                  { id: "act", header: "", cell: (d) => d.DeploymentNumber && d.State !== "ROLLED_BACK" ? <Button variant="inline-link" onClick={() => void stopDeploy(d.DeploymentNumber!)}>Rollback</Button> : null },
                ]}
                empty={<Box>No deployments</Box>}
              />
            </SpaceBetween>
          ),
        },
        {
          id: "tester",
          label: "Config tester",
          content: (
            <SpaceBetween size="s">
              <SpaceBetween direction="horizontal" size="xs">
                <Select selectedOption={envOpts.find((o) => o.value === effEnvId) ?? null} onChange={({ detail }) => setSelEnvId(detail.selectedOption.value || "")} options={envOpts} placeholder="Environment" />
                <Select selectedOption={profOpts.find((o) => o.value === effProfId) ?? null} onChange={({ detail }) => setSelProfId(detail.selectedOption.value || "")} options={profOpts} placeholder="Profile" />
                <Button variant="primary" loading={busy} disabled={!effEnvId || !effProfId} onClick={() => void testPoll()}>GetLatestConfiguration</Button>
              </SpaceBetween>
              {polledVer && <Textarea rows={4} readOnly value={polledPayload} />}
            </SpaceBetween>
          ),
        },
      ]}
    />
  );
}

export function AppConfigPage() {
  const { activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  useLayoutContentType("table");

  const q = useQuery({
    queryKey: ["appconfig", activeRegion],
    queryFn: () => awsRest<{ Items?: AppConfigApp[] }>("appconfig", "ListApplications", "GET", "/applications", { region: activeRegion, parseJson: true }),
  });

  const selectRef = useRef<((items: readonly AppConfigApp[]) => void) | null>(null);
  const columns = useMemo<AwsColumnDef<AppConfigApp>[]>(
    () => [
      { id: "name", header: "Name", alwaysVisible: true, sortValue: (a) => a.Name || "", cell: (a) => <Link onFollow={() => selectRef.current?.([a])}>{a.Name || "—"}</Link> },
      { id: "id", header: "ID", sortValue: (a) => a.Id || "", cell: (a) => <AwsCopyableValue value={a.Id} copyLabel="Application ID" /> },
      { id: "desc", header: "Description", sortValue: (a) => a.Description || "", cell: (a) => a.Description || "—" },
    ],
    [],
  );

  const col = useAwsCollection<AppConfigApp>({
    items: q.data?.Items ?? [],
    columnDefinitions: columns,
    trackBy: (a) => a.Id || a.Name || "",
    storageKey: "appconfig.applications",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter applications",
    filteringProperties: [
      { key: "name", propertyLabel: "Name", getValue: (a) => a.Name },
      { key: "id", propertyLabel: "ID", getValue: (a) => a.Id },
      { key: "description", propertyLabel: "Description", getValue: (a) => a.Description },
    ],
    resetKey: activeRegion,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No applications",
    emptySubtitle: "No AppConfig applications found.",
    emptyAction: <Button variant="primary" onClick={() => setCreateOpen(true)}>Create application</Button>,
    tableLabel: "AppConfig applications",
  });
  selectRef.current = col.setSelectedItems;

  const [createOpen, setCreateOpen] = useState(false);
  const [deleteModal, setDeleteModal] = useState<AppConfigApp[] | null>(null);
  const [name, setName] = useState("");
  const [desc, setDesc] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (col.selectedItems.length !== 1) { clearSplitPanel(); return; }
    const a = col.selectedItems[0];
    setSplitPanel({
      header: `Application: ${a.Name || a.Id || ""}`,
      content: <AppDetailsPanel app={a} activeRegion={activeRegion} />,
    });
  }, [col.selectedItems, activeRegion, setSplitPanel, clearSplitPanel]);

  const handleCreate = async () => {
    setBusy(true);
    try {
      await awsRest("appconfig", "CreateApplication", "POST", "/applications", { body: { Name: name.trim(), Description: desc.trim() }, region: activeRegion, parseJson: true });
      notifySuccess(`Created AppConfig application ${name.trim()}`);
      setCreateOpen(false);
      setName("");
      setDesc("");
      qc.invalidateQueries({ queryKey: ["appconfig"] });
    } catch (e) {
      notifyError("Create application failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create application"
        description="Organize runtime configurations and feature flags in AWS AppConfig."
        service="appconfig"
        view="applications"
        iconId="appconfig"
        submitLabel="Create"
        loading={busy}
        submitDisabled={!name.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">Application details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Name">
              <Input value={name} onChange={({ detail }) => setName(detail.value)} placeholder="feature-flags" />
            </FormField>
            <FormField label="Description - optional">
              <Input value={desc} onChange={({ detail }) => setDesc(detail.value)} placeholder="Application runtime flags" />
            </FormField>
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  return (
    <SpaceBetween size="l">
      {q.isError && <AccessDeniedAlert error={q.error} />}

      <Table<AppConfigApp>
        {...col.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={col.headerCounter}
            info={<AwsInfoLink service="appconfig" view="applications" />}
            description="Deploy dynamic configuration and feature flags safely."
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => void q.refetch()} />
                <ButtonDropdown
                  disabled={col.selectedItems.length === 0 || busy}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteModal([...col.selectedItems]);
                  }}
                  items={[{ id: "delete", text: col.selectedItems.length > 1 ? `Delete (${col.selectedItems.length})` : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>Create application</Button>
              </SpaceBetween>
            }
          >
            <SpaceBetween direction="horizontal" size="xs">
              <ServiceIcon id="appconfig" size="sm" />
              <span>AWS AppConfig Applications</span>
            </SpaceBetween>
          </Header>
        }
      />

      <AwsConfirmDeleteModal
        visible={deleteModal !== null}
        title={`Delete application${(deleteModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="application"
        resourceNames={(deleteModal ?? []).map((a) => a.Name || a.Id || "")}
        confirmWord={(deleteModal?.length ?? 0) === 1 ? deleteModal![0].Name || deleteModal![0].Id || "delete" : "delete"}
        loading={busy}
        onDismiss={() => setDeleteModal(null)}
        onConfirm={async () => {
          const items = deleteModal ?? [];
          if (items.length === 0) return;
          setBusy(true);
          try {
            for (const a of items) {
              if (a.Id) await awsRest("appconfig", "DeleteApplication", "DELETE", `/applications/${encodeURIComponent(a.Id)}`, { region: activeRegion });
            }
            notifySuccess(`Deleted ${items.length} application(s)`);
            col.setSelectedItems([]);
            setDeleteModal(null);
            qc.invalidateQueries({ queryKey: ["appconfig"] });
          } catch (e) {
            notifyError("Delete application failed", e instanceof Error ? e.message : String(e));
          } finally {
            setBusy(false);
          }
        }}
      />
    </SpaceBetween>
  );
}
