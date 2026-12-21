import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@cloudscape-design/components/alert";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import ExpandableSection from "@cloudscape-design/components/expandable-section";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import {
  fetchCTOverview,
  provisionCTAccount,
  setupLandingZone,
  toggleCTControl,
} from "../api";
import { awsRest } from "../awsClient";
import { ResourceLabel } from "../components/ResourceTable";
import {
  AwsCopyableValue,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

interface CTControlRow {
  identifier: string;
  name: string;
  behavior: string;
  severity: string;
}

interface CTFindingRow {
  control_name: string;
  account_id: string;
  resource_id: string;
  status: string;
  message: string;
}

export function ControlTowerPage() {
  const qc = useQueryClient();
  const { route, navigate, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const q = useQuery({ queryKey: ["controltower"], queryFn: fetchCTOverview });
  const activeView = route.view || "dashboard";
  useLayoutContentType("default");
  const [behaviorFilter, setBehaviorFilter] = useState("ALL");
  const [err, setErr] = useState("");
  const [targetOU, setTargetOU] = useState("");
  const [factoryOpen, setFactoryOpen] = useState(false);
  const [acctName, setAcctName] = useState("");
  const [acctEmail, setAcctEmail] = useState("");
  const [confirmDeleteLZ, setConfirmDeleteLZ] = useState(false);
  const [baselinesExpanded, setBaselinesExpanded] = useState(false);

  const data = q.data;
  const lz = data?.landing_zone;
  const baselinesQ = useQuery({
    queryKey: ["ct-baselines", activeRegion],
    queryFn: async () => {
      const cat = await awsRest<{ baselines?: Array<{ arn: string; name: string; description: string }> }>(
        "controltower", "ListBaselines", "POST", "/list-baselines", { body: {}, region: activeRegion, parseJson: true },
      );
      const en = await awsRest<{ enabledBaselines?: Array<{ arn: string; baselineIdentifier: string; target_ou_id: string; status: string }> }>(
        "controltower", "ListEnabledBaselines", "POST", "/list-enabled-baselines", { body: {}, region: activeRegion, parseJson: true },
      );
      return { catalog: cat.baselines ?? [], enabled: en.enabledBaselines ?? [] };
    },
    enabled: Boolean(lz) && baselinesExpanded,
  });
  const selectedOU = targetOU || lz?.sandbox_ou_id || "";
  const enabledControls = useMemo(() => data?.enabled_controls ?? [], [data?.enabled_controls]);
  const filteredCatalog = useMemo(
    () => (data?.catalog ?? []).filter((c) => behaviorFilter === "ALL" || c.behavior === behaviorFilter),
    [data?.catalog, behaviorFilter],
  );

  const refresh = async () => {
    await qc.invalidateQueries({ queryKey: ["controltower"] });
    await qc.invalidateQueries({ queryKey: ["organizations"] });
    await qc.invalidateQueries({ queryKey: ["session"] });
  };

  const run = async (fn: () => Promise<unknown>): Promise<boolean> => {
    setErr("");
    try {
      await fn();
      await refresh();
      return true;
    } catch (e) {
      setErr(e instanceof Error ? e.message : "Operation failed");
      return false;
    }
  };

  const ctrlColumns = useMemo<AwsColumnDef<CTControlRow>[]>(
    () => [
      { id: "name", header: "Control", alwaysVisible: true, sortValue: (c) => c.name, cell: (c) => <ResourceLabel type="guardrail" name={c.name} subtext={c.identifier} /> },
      { id: "behavior", header: "Behavior", width: 130, sortValue: (c) => c.behavior, cell: (c) => <Badge color={c.behavior === "PREVENTIVE" ? "blue" : "grey"}>{c.behavior}</Badge> },
      { id: "severity", header: "Severity", width: 100, sortValue: (c) => c.severity, cell: (c) => <Badge color={c.severity === "HIGH" ? "red" : "blue"}>{c.severity}</Badge> },
      {
        id: "status",
        header: "Status",
        width: 110,
        sortValue: (c) => (enabledControls.some((ec) => ec.controlIdentifier === c.identifier && ec.target_ou_id === selectedOU) ? "Enabled" : "Disabled"),
        cell: (c) => {
          const on = enabledControls.some((ec) => ec.controlIdentifier === c.identifier && ec.target_ou_id === selectedOU);
          return on ? <StatusIndicator type="success">Enabled</StatusIndicator> : <StatusIndicator type="stopped">Disabled</StatusIndicator>;
        },
      },
      {
        id: "actions",
        header: "Action",
        width: 110,
        cell: (c) => {
          const on = enabledControls.some((ec) => ec.controlIdentifier === c.identifier && ec.target_ou_id === selectedOU);
          return on ? (
            <Button onClick={() => run(() => toggleCTControl("disable", c.identifier, selectedOU))}>Disable</Button>
          ) : (
            <Button variant="primary" onClick={() => run(() => toggleCTControl("enable", c.identifier, selectedOU))}>Enable</Button>
          );
        },
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [enabledControls, selectedOU],
  );

  const findingColumns = useMemo<AwsColumnDef<CTFindingRow>[]>(
    () => [
      { id: "control", header: "Control", alwaysVisible: true, sortValue: (f) => f.control_name, cell: (f) => <ResourceLabel type="guardrail" name={f.control_name} /> },
      { id: "account", header: "Account", sortValue: (f) => f.account_id, cell: (f) => <AwsCopyableValue value={f.account_id} copyLabel="Account ID" /> },
      { id: "resource", header: "Resource", sortValue: (f) => f.resource_id, cell: (f) => <AwsCopyableValue value={f.resource_id} copyLabel="Resource ID" /> },
      {
        id: "status",
        header: "Status",
        sortValue: (f) => f.status,
        cell: (f) => <StatusIndicator type={f.status === "COMPLIANT" ? "success" : "error"}>{f.status}</StatusIndicator>,
      },
      { id: "msg", header: "Detail", sortValue: (f) => f.message, cell: (f) => f.message },
    ],
    [],
  );

  const ctrlCol = useAwsCollection<CTControlRow>({
    items: filteredCatalog,
    columnDefinitions: ctrlColumns,
    trackBy: (c) => c.identifier,
    storageKey: "controltower.controls",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter controls",
    filteringProperties: [
      { key: "name", propertyLabel: "Control", getValue: (c) => c.name },
      { key: "identifier", propertyLabel: "Identifier", getValue: (c) => c.identifier },
      { key: "behavior", propertyLabel: "Behavior", getValue: (c) => c.behavior },
      { key: "severity", propertyLabel: "Severity", getValue: (c) => c.severity },
    ],
    resetKey: behaviorFilter,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No controls",
    emptySubtitle: "No matching controls found.",
    tableLabel: "Control Tower guardrails",
  });

  const findingCol = useAwsCollection<CTFindingRow>({
    items: (data?.findings ?? []) as CTFindingRow[],
    columnDefinitions: findingColumns,
    trackBy: (f) => `${f.control_name}:${f.account_id}:${f.resource_id}`,
    storageKey: "controltower.findings",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter findings",
    filteringProperties: [
      { key: "control", propertyLabel: "Control", getValue: (f) => f.control_name },
      { key: "account", propertyLabel: "Account", getValue: (f) => f.account_id },
      { key: "status", propertyLabel: "Status", getValue: (f) => f.status },
    ],
    resetKey: activeView,
    stickyHeader: false,
    loading: q.isLoading,
    emptyTitle: "No findings",
    emptySubtitle: "No detective guardrail findings yet.",
    tableLabel: "Compliance findings",
  });

  useEffect(() => {
    if (activeView === "controls" && ctrlCol.selectedItems.length === 1) {
      const c = ctrlCol.selectedItems[0];
      setSplitPanel({
        header: `Control: ${c.name}`,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Identifier", value: <AwsCopyableValue value={c.identifier} copyLabel="Control identifier" /> },
              { label: "Behavior", value: c.behavior },
              { label: "Severity", value: c.severity },
            ]}
          />
        ),
      });
    } else if (activeView === "findings" && findingCol.selectedItems.length === 1) {
      const f = findingCol.selectedItems[0];
      setSplitPanel({
        header: `Finding: ${f.control_name}`,
        content: (
          <KeyValuePairs
            columns={2}
            items={[
              { label: "Account", value: <AwsCopyableValue value={f.account_id} copyLabel="Account ID" /> },
              { label: "Resource", value: <AwsCopyableValue value={f.resource_id} copyLabel="Resource ID" /> },
              { label: "Status", value: f.status },
              { label: "Detail", value: f.message },
            ]}
          />
        ),
      });
    } else {
      clearSplitPanel();
    }
  }, [activeView, ctrlCol.selectedItems, findingCol.selectedItems, setSplitPanel, clearSplitPanel]);

  if (q.isLoading) return <Box padding="l">Loading Control Tower…</Box>;
  if (q.isError) {
    return (
      <Container header={<Header variant="h1">Control Tower</Header>}>
        <SpaceBetween size="m">
          <Alert type="error">
            {q.error instanceof Error ? q.error.message : "Failed to load Control Tower overview"}
          </Alert>
          <Button onClick={() => q.refetch()}>Retry</Button>
        </SpaceBetween>
      </Container>
    );
  }
  if (!data || !lz) {
    return (
      <Container header={<Header variant="h1">Control Tower</Header>}>
        <SpaceBetween size="m">
          {err && <Alert type="error">{err}</Alert>}
          <Box>No Landing Zone is configured yet. Setting up a Landing Zone bootstraps Security OU (Log Archive &amp; Audit) and Sandbox OU.</Box>
          <Button variant="primary" onClick={() => run(setupLandingZone)}>
            Set up Landing Zone
          </Button>
        </SpaceBetween>
      </Container>
    );
  }

  const ouOptions = (data.ous || []).map((o) => ({ label: `${o.Name} (${o.Id})`, value: o.Id }));
  const totalFindings = (data.findings || []).length;
  const compliantFindings = (data.findings || []).filter((f) => f.status === "COMPLIANT").length;
  const nonCompliantFindings = totalFindings - compliantFindings;

  return (
    <SpaceBetween size="l">
      {err && <Alert type="error" dismissible onDismiss={() => setErr("")}>{err}</Alert>}
      <Container
        header={
          <Header
            variant="h1"
            info={<AwsInfoLink service="controltower" view={activeView} />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant={activeView === "dashboard" ? "primary" : "normal"} onClick={() => navigate("controltower", "dashboard")}>
                  Dashboard
                </Button>
                <Button variant={activeView === "controls" ? "primary" : "normal"} onClick={() => navigate("controltower", "controls")}>
                  Controls
                </Button>
                <Button variant={activeView === "findings" ? "primary" : "normal"} onClick={() => navigate("controltower", "findings")}>
                  Findings
                </Button>
                <Button onClick={() => run(() => awsRest("controltower", "UpdateLandingZone", "POST", "/update-landing-zone", { body: { landingZoneIdentifier: lz.arn, version: "3.3" }, parseJson: true }))}>
                  Update LZ
                </Button>
                <Button onClick={() => run(() => awsRest("controltower", "ResetLandingZone", "POST", "/reset-landing-zone", { body: { landingZoneIdentifier: lz.arn }, parseJson: true }))}>
                  Reset LZ
                </Button>
                <Button onClick={() => setConfirmDeleteLZ(true)}>
                  Delete LZ
                </Button>
                <Button variant="primary" onClick={() => setFactoryOpen(true)}>Provision Account</Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap">
              <ServiceIcon id="controltower" size="md" />
              <span>Control Tower Landing Zone</span>
            </span>
          </Header>
        }
      >
        <KeyValuePairs
          columns={4}
          items={[
            { label: "Status", value: <StatusIndicator type="success">{lz.status}</StatusIndicator> },
            { label: "Version", value: lz.version },
            { label: "Security OU", value: <AwsCopyableValue value={lz.security_ou_id} copyLabel="Security OU ID" /> },
            { label: "Sandbox OU", value: <AwsCopyableValue value={lz.sandbox_ou_id} copyLabel="Sandbox OU ID" /> },
          ]}
        />
      </Container>

      {(activeView === "dashboard" || activeView === "controls") && (
        <>
          <Table<CTControlRow>
            {...ctrlCol.tableProps}
            stickyHeader={false}
            wrapLines
            header={
              <Header
                counter={ctrlCol.headerCounter}
                actions={
                  <SpaceBetween direction="horizontal" size="xs">
                    <Select
                      selectedOption={{ value: behaviorFilter, label: behaviorFilter === "ALL" ? "All behaviors" : behaviorFilter }}
                      onChange={({ detail }) => setBehaviorFilter(detail.selectedOption.value || "ALL")}
                      options={[
                        { value: "ALL", label: "All behaviors" },
                        { value: "PREVENTIVE", label: "PREVENTIVE" },
                        { value: "DETECTIVE", label: "DETECTIVE" },
                      ]}
                    />
                    <Select
                      options={ouOptions}
                      selectedOption={ouOptions.find((o) => o.value === selectedOU) ?? null}
                      onChange={({ detail }) => setTargetOU(detail.selectedOption.value || "")}
                    />
                  </SpaceBetween>
                }
              >
                Guardrails
              </Header>
            }
          />
          <ExpandableSection
            headerText={`Baselines (${baselinesQ.data?.catalog.length ?? 0})`}
            variant="container"
            expanded={baselinesExpanded}
            onChange={({ detail }) => setBaselinesExpanded(detail.expanded)}
          >
            <Table
              variant="embedded"
              loading={baselinesQ.isFetching}
              items={baselinesQ.data?.catalog ?? []}
              trackBy="arn"
              columnDefinitions={[
                { id: "name", header: "Baseline", cell: (b) => b.name },
                { id: "desc", header: "Description", cell: (b) => b.description },
                {
                  id: "status",
                  header: "Status on OU",
                  cell: (b) => {
                    const hit = (baselinesQ.data?.enabled ?? []).find(
                      (eb) => eb.baselineIdentifier === b.arn && eb.target_ou_id === selectedOU,
                    );
                    return hit ? <StatusIndicator type="success">Enabled</StatusIndicator> : <StatusIndicator type="stopped">Disabled</StatusIndicator>;
                  },
                },
                {
                  id: "act",
                  header: "Action",
                  cell: (b) => {
                    const hit = (baselinesQ.data?.enabled ?? []).find(
                      (eb) => eb.baselineIdentifier === b.arn && eb.target_ou_id === selectedOU,
                    );
                    return hit ? (
                      <Button
                        onClick={async () => {
                          await run(() =>
                            awsRest("controltower", "DisableBaseline", "POST", "/disable-baseline", {
                              body: { enabledBaselineIdentifier: hit.arn },
                              region: activeRegion,
                              parseJson: true,
                            }),
                          );
                          await baselinesQ.refetch();
                        }}
                      >
                        Disable baseline
                      </Button>
                    ) : (
                      <Button
                        variant="primary"
                        disabled={!selectedOU}
                        onClick={async () => {
                          await run(() =>
                            awsRest("controltower", "EnableBaseline", "POST", "/enable-baseline", {
                              body: { baselineIdentifier: b.arn, baselineVersion: "4.0", targetIdentifier: selectedOU },
                              region: activeRegion,
                              parseJson: true,
                            }),
                          );
                          await baselinesQ.refetch();
                        }}
                      >
                        Enable baseline
                      </Button>
                    );
                  },
                },
              ]}
              empty={<Box textAlign="center">No baselines available.</Box>}
            />
          </ExpandableSection>
        </>
      )}

      {(activeView === "dashboard" || activeView === "findings") && (
        <SpaceBetween size="m">
          <Container header={<Header variant="h2">Compliance summary</Header>}>
            <KeyValuePairs
              columns={3}
              items={[
                { label: "Evaluated resources", value: String(totalFindings) },
                { label: "Compliant", value: <StatusIndicator type="success">{compliantFindings}</StatusIndicator> },
                { label: "Non-compliant", value: <StatusIndicator type={nonCompliantFindings > 0 ? "error" : "success"}>{nonCompliantFindings}</StatusIndicator> },
              ]}
            />
          </Container>
          <Table<CTFindingRow>
            {...findingCol.tableProps}
            stickyHeader={false}
            header={<Header counter={findingCol.headerCounter}>Compliance Findings</Header>}
          />
        </SpaceBetween>
      )}

      <Modal
        visible={factoryOpen}
        onDismiss={() => setFactoryOpen(false)}
        header="Account Factory — Provision Account"
        footer={
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={() => setFactoryOpen(false)}>Cancel</Button>
            <Button
              variant="primary"
              onClick={async () => {
                if (await run(() => provisionCTAccount(acctName, acctEmail, selectedOU))) {
                  setFactoryOpen(false);
                  setAcctName("");
                  setAcctEmail("");
                }
              }}
            >
              Provision
            </Button>
          </SpaceBetween>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Account Name">
            <Input value={acctName} onChange={({ detail }) => setAcctName(detail.value)} placeholder="AppSandbox" />
          </FormField>
          <FormField label="Email">
            <Input value={acctEmail} onChange={({ detail }) => setAcctEmail(detail.value)} placeholder="app-sandbox@arena.local" />
          </FormField>
          <FormField label="Target OU">
            <Select
              options={ouOptions}
              selectedOption={ouOptions.find((o) => o.value === selectedOU) ?? null}
              onChange={({ detail }) => setTargetOU(detail.selectedOption.value || "")}
            />
          </FormField>
        </SpaceBetween>
      </Modal>
      <Modal
        visible={confirmDeleteLZ}
        onDismiss={() => setConfirmDeleteLZ(false)}
        header="Delete Landing Zone"
        footer={
          <Box float="right">
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => setConfirmDeleteLZ(false)}>Cancel</Button>
              <Button
                variant="primary"
                onClick={async () => {
                  if (await run(() => awsRest("controltower", "DeleteLandingZone", "POST", "/delete-landing-zone", { body: { landingZoneIdentifier: lz.arn }, parseJson: true }))) {
                    setConfirmDeleteLZ(false);
                  }
                }}
              >
                Delete
              </Button>
            </SpaceBetween>
          </Box>
        }
      >
        <Box>Are you sure you want to delete the Control Tower Landing Zone? All enabled controls will be disabled.</Box>
      </Modal>
    </SpaceBetween>
  );
}
