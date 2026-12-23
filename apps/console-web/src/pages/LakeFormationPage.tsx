import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Checkbox from "@cloudscape-design/components/checkbox";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Multiselect from "@cloudscape-design/components/multiselect";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { CodeEditorPanel } from "../components/CodeEditorPanel";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsCreatePage,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

interface LFResource {
  ResourceArn?: string;
  RoleArn?: string;
  UseServiceLinkedRole?: boolean;
  LastModified?: string;
}
interface LFPerm {
  Principal?: { DataLakePrincipalIdentifier?: string };
  Resource?: {
    Database?: { Name?: string };
    Table?: { DatabaseName?: string; Name?: string };
    LFTagPolicy?: { ResourceType?: string };
  };
  Permissions?: string[];
  PermissionsWithGrantOption?: string[];
}
interface LFTag {
  TagKey?: string;
  TagValues?: string[];
}
interface LFSettings {
  DataLakeAdmins?: Array<{ DataLakePrincipalIdentifier?: string }>;
  CreateDatabaseDefaultPermissions?: Array<{
    Principal?: { DataLakePrincipalIdentifier?: string };
    Permissions?: string[];
  }>;
  CreateTableDefaultPermissions?: Array<{
    Principal?: { DataLakePrincipalIdentifier?: string };
    Permissions?: string[];
  }>;
}

const PERM_OPTIONS = [
  { label: "ALL", value: "ALL" },
  { label: "SELECT", value: "SELECT" },
  { label: "INSERT", value: "INSERT" },
  { label: "DELETE", value: "DELETE" },
  { label: "DESCRIBE", value: "DESCRIBE" },
  { label: "ALTER", value: "ALTER" },
  { label: "DROP", value: "DROP" },
  { label: "CREATE_TABLE", value: "CREATE_TABLE" },
];

function formatLFResource(r?: LFPerm["Resource"]): string {
  if (!r) return "—";
  if (r.Table) return `Table: ${r.Table.DatabaseName}.${r.Table.Name}`;
  if (r.Database) return `Database: ${r.Database.Name}`;
  if (r.LFTagPolicy) return `LF-Tag Policy (${r.LFTagPolicy.ResourceType || "TABLE"})`;
  return "—";
}

function resourceTypeLabel(r?: LFPerm["Resource"]): string {
  if (!r) return "Unknown";
  if (r.Table) return "Table";
  if (r.Database) return "Database";
  if (r.LFTagPolicy) return "LF-Tag policy";
  return "Resource";
}

export function LakeFormationPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view =
    route.view === "locations"
      ? "locations"
      : route.view === "permissions"
        ? "permissions"
        : route.view === "lf-tags"
          ? "lf-tags"
          : "settings";
  useLayoutContentType(view === "settings" ? "default" : "table");

  const settingsQ = useQuery({
    queryKey: ["lf", "settings", activeRegion],
    queryFn: () =>
      awsRest<{ DataLakeSettings?: LFSettings }>("lakeformation", "GetDataLakeSettings", "POST", "/GetDataLakeSettings", {
        region: activeRegion,
        body: {},
        parseJson: true,
      }),
    enabled: view === "settings",
  });
  const locsQ = useQuery({
    queryKey: ["lf", "locations", activeRegion],
    queryFn: () =>
      awsRest<{ ResourceInfoList?: LFResource[] }>("lakeformation", "ListResources", "POST", "/ListResources", {
        region: activeRegion,
        body: {},
        parseJson: true,
      }),
    enabled: view === "locations",
  });
  const permsQ = useQuery({
    queryKey: ["lf", "permissions", activeRegion],
    queryFn: () =>
      awsRest<{ PrincipalResourcePermissions?: LFPerm[] }>("lakeformation", "ListPermissions", "POST", "/ListPermissions", {
        region: activeRegion,
        body: {},
        parseJson: true,
      }),
    enabled: view === "permissions",
  });
  const tagsQ = useQuery({
    queryKey: ["lf", "tags", activeRegion],
    queryFn: () =>
      awsRest<{ LFTags?: LFTag[] }>("lakeformation", "ListLFTags", "POST", "/ListLFTags", {
        region: activeRegion,
        body: {},
        parseJson: true,
      }),
    enabled: view === "lf-tags",
  });

  const [adminsText, setAdminsText] = useState("");
  const [iamFallbackDB, setIamFallbackDB] = useState(true);
  const [iamFallbackTbl, setIamFallbackTbl] = useState(true);

  useEffect(() => {
    const s = settingsQ.data?.DataLakeSettings;
    if (!s) return;
    setAdminsText((s.DataLakeAdmins ?? []).map((a) => a.DataLakePrincipalIdentifier || "").filter(Boolean).join(", "));
    setIamFallbackDB(
      (s.CreateDatabaseDefaultPermissions ?? []).some(
        (p) => p.Principal?.DataLakePrincipalIdentifier === "IAM_ALLOWED_PRINCIPALS",
      ),
    );
    setIamFallbackTbl(
      (s.CreateTableDefaultPermissions ?? []).some(
        (p) => p.Principal?.DataLakePrincipalIdentifier === "IAM_ALLOWED_PRINCIPALS",
      ),
    );
  }, [settingsQ.data]);

  const locations = useMemo(() => locsQ.data?.ResourceInfoList ?? [], [locsQ.data?.ResourceInfoList]);
  const perms = useMemo(() => permsQ.data?.PrincipalResourcePermissions ?? [], [permsQ.data?.PrincipalResourcePermissions]);
  const lfTags = useMemo(() => tagsQ.data?.LFTags ?? [], [tagsQ.data?.LFTags]);

  const locCols = useMemo<AwsColumnDef<LFResource>[]>(
    () => [
      { id: "arn", header: "S3 resource ARN", alwaysVisible: true, sortValue: (r) => r.ResourceArn || "", cell: (r) => <AwsCopyableValue value={r.ResourceArn} copyLabel="ARN" /> },
      { id: "role", header: "IAM role ARN", sortValue: (r) => r.RoleArn || "", cell: (r) => <AwsCopyableValue value={r.RoleArn} copyLabel="role ARN" /> },
      { id: "slr", header: "Service-linked role", cell: (r) => <StatusIndicator type="info">{r.UseServiceLinkedRole ? "Enabled" : "Custom role"}</StatusIndicator> },
    ],
    [],
  );
  const permCols = useMemo<AwsColumnDef<LFPerm>[]>(
    () => [
      { id: "p", header: "Principal", alwaysVisible: true, sortValue: (r) => r.Principal?.DataLakePrincipalIdentifier || "", cell: (r) => <AwsCopyableValue value={r.Principal?.DataLakePrincipalIdentifier} copyLabel="principal" /> },
      { id: "type", header: "Resource type", sortValue: (r) => resourceTypeLabel(r.Resource), cell: (r) => resourceTypeLabel(r.Resource) },
      { id: "res", header: "Resource", sortValue: (r) => formatLFResource(r.Resource), cell: (r) => formatLFResource(r.Resource) },
      { id: "perms", header: "Permissions", cell: (r) => (r.Permissions ?? []).join(", ") || "—" },
    ],
    [],
  );
  const tagCols = useMemo<AwsColumnDef<LFTag>[]>(
    () => [
      { id: "k", header: "Tag key", alwaysVisible: true, sortValue: (r) => r.TagKey || "", cell: (r) => r.TagKey || "—" },
      { id: "v", header: "Tag values", cell: (r) => (r.TagValues ?? []).join(", ") || "—" },
      { id: "count", header: "Values count", sortValue: (r) => (r.TagValues ?? []).length, cell: (r) => String((r.TagValues ?? []).length) },
    ],
    [],
  );

  const locCol = useAwsCollection({
    items: locations,
    columnDefinitions: locCols,
    trackBy: (r) => r.ResourceArn || "",
    storageKey: "lf.locs",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter data lake locations",
    filteringProperties: [
      { key: "arn", propertyLabel: "S3 resource ARN", getValue: (r) => r.ResourceArn },
      { key: "role", propertyLabel: "IAM role ARN", getValue: (r) => r.RoleArn },
    ],
    emptyTitle: "No registered S3 locations",
    emptySubtitle: "Register an Amazon S3 bucket or prefix to manage data lake access.",
  });
  const permCol = useAwsCollection({
    items: perms,
    columnDefinitions: permCols,
    trackBy: (r) => `${r.Principal?.DataLakePrincipalIdentifier}-${formatLFResource(r.Resource)}`,
    storageKey: "lf.perms",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter data lake permissions",
    filteringProperties: [
      { key: "principal", propertyLabel: "Principal", getValue: (r) => r.Principal?.DataLakePrincipalIdentifier },
      { key: "resourceType", propertyLabel: "Resource type", getValue: (r) => resourceTypeLabel(r.Resource) },
      { key: "resource", propertyLabel: "Resource", getValue: (r) => formatLFResource(r.Resource) },
    ],
    emptyTitle: "No Lake Formation permissions",
    emptySubtitle: "Grant fine-grained database, table, or LF-Tag permissions to IAM principals.",
  });
  const tagCol = useAwsCollection({
    items: lfTags,
    columnDefinitions: tagCols,
    trackBy: (r) => r.TagKey || "",
    storageKey: "lf.tags",
    selectionType: "single",
    filterMode: "property",
    filteringPlaceholder: "Filter LF-Tags",
    filteringProperties: [
      { key: "key", propertyLabel: "Tag key", getValue: (r) => r.TagKey },
      { key: "values", propertyLabel: "Tag values", getValue: (r) => r.TagValues ?? [] },
    ],
    emptyTitle: "No LF-Tags",
    emptySubtitle: "Create LF-Tags to implement tag-based access control across your data catalog.",
  });

  const selLoc = view === "locations" ? locCol.selectedItems[0] : undefined;
  const selPerm = view === "permissions" ? permCol.selectedItems[0] : undefined;
  const selTag = view === "lf-tags" ? tagCol.selectedItems[0] : undefined;

  useEffect(() => {
    if (selLoc) {
      setSplitPanel({
        header: selLoc.ResourceArn || "Data lake location",
        content: (
          <Tabs
            tabs={[
              {
                id: "details",
                label: "Details",
                content: (
                  <KeyValuePairs
                    columns={2}
                    items={[
                      { label: "S3 resource ARN", value: <AwsCopyableValue value={selLoc.ResourceArn} copyLabel="ARN" /> },
                      { label: "IAM role ARN", value: <AwsCopyableValue value={selLoc.RoleArn} copyLabel="role ARN" /> },
                      { label: "Service-linked role", value: selLoc.UseServiceLinkedRole ? "Enabled" : "Custom IAM role" },
                      { label: "Region", value: activeRegion },
                    ]}
                  />
                ),
              },
              {
                id: "json",
                label: "JSON",
                content: <CodeEditorPanel readOnly language="json" value={JSON.stringify(selLoc, null, 2)} rows={8} />,
              },
            ]}
          />
        ),
      });
    } else if (selPerm) {
      setSplitPanel({
        header: `${resourceTypeLabel(selPerm.Resource)} permission`,
        content: (
          <Tabs
            tabs={[
              {
                id: "details",
                label: "Details",
                content: (
                  <KeyValuePairs
                    columns={2}
                    items={[
                      { label: "Principal", value: <AwsCopyableValue value={selPerm.Principal?.DataLakePrincipalIdentifier} copyLabel="principal" /> },
                      { label: "Resource", value: formatLFResource(selPerm.Resource) },
                      { label: "Permissions", value: (selPerm.Permissions ?? []).join(", ") || "—" },
                      { label: "Grant option", value: (selPerm.PermissionsWithGrantOption ?? []).join(", ") || "None" },
                    ]}
                  />
                ),
              },
              {
                id: "json",
                label: "JSON",
                content: <CodeEditorPanel readOnly language="json" value={JSON.stringify(selPerm, null, 2)} rows={10} />,
              },
            ]}
          />
        ),
      });
    } else if (selTag) {
      setSplitPanel({
        header: `LF-Tag: ${selTag.TagKey || ""}`,
        content: (
          <Tabs
            tabs={[
              {
                id: "details",
                label: "Details",
                content: (
                  <KeyValuePairs
                    columns={2}
                    items={[
                      { label: "Tag key", value: selTag.TagKey || "—" },
                      { label: "Allowed values", value: (selTag.TagValues ?? []).join(", ") || "—" },
                      { label: "Region", value: activeRegion },
                    ]}
                  />
                ),
              },
              {
                id: "json",
                label: "JSON",
                content: <CodeEditorPanel readOnly language="json" value={JSON.stringify(selTag, null, 2)} rows={8} />,
              },
            ]}
          />
        ),
      });
    } else {
      clearSplitPanel();
    }
  }, [selLoc, selPerm, selTag, activeRegion, setSplitPanel, clearSplitPanel]);

  useEffect(() => () => clearSplitPanel(), [clearSplitPanel]);

  const [createOpen, setCreateOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [val1, setVal1] = useState("");
  const [val2, setVal2] = useState("");
  const [tableInput, setTableInput] = useState("");
  const [selectedPerms, setSelectedPerms] = useState<string[]>(["SELECT"]);
  const [busy, setBusy] = useState(false);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const saveSettings = async () => {
    setBusy(true);
    try {
      const admins = adminsText
        .split(",")
        .map((s) => s.trim())
        .filter(Boolean)
        .map((id) => ({ DataLakePrincipalIdentifier: id }));
      await awsRest("lakeformation", "PutDataLakeSettings", "POST", "/PutDataLakeSettings", {
        region: activeRegion,
        body: {
          DataLakeSettings: {
            DataLakeAdmins: admins,
            CreateDatabaseDefaultPermissions: iamFallbackDB
              ? [{ Principal: { DataLakePrincipalIdentifier: "IAM_ALLOWED_PRINCIPALS" }, Permissions: ["ALL"] }]
              : [],
            CreateTableDefaultPermissions: iamFallbackTbl
              ? [{ Principal: { DataLakePrincipalIdentifier: "IAM_ALLOWED_PRINCIPALS" }, Permissions: ["ALL"] }]
              : [],
          },
        },
        parseJson: true,
      });
      notifySuccess("Saved Lake Formation settings");
      await qc.invalidateQueries({ queryKey: ["lf", "settings"] });
    } catch (e) {
      notifyError("Save settings failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleCreate = async () => {
    if (!val1.trim()) return;
    setBusy(true);
    try {
      if (view === "locations") {
        await awsRest("lakeformation", "RegisterResource", "POST", "/RegisterResource", {
          region: activeRegion,
          body: { ResourceArn: val1.trim(), RoleArn: val2.trim() || undefined, UseServiceLinkedRole: !val2.trim() },
          parseJson: true,
        });
        await qc.invalidateQueries({ queryKey: ["lf", "locations"] });
      } else if (view === "lf-tags") {
        await awsRest("lakeformation", "CreateLFTag", "POST", "/CreateLFTag", {
          region: activeRegion,
          body: { TagKey: val1.trim(), TagValues: val2.split(",").map((s) => s.trim()).filter(Boolean) },
          parseJson: true,
        });
        await qc.invalidateQueries({ queryKey: ["lf", "tags"] });
      } else if (view === "permissions") {
        const resource = tableInput.trim()
          ? { Table: { DatabaseName: val2.trim() || "default", Name: tableInput.trim() } }
          : { Database: { Name: val2.trim() || "default" } };
        await awsRest("lakeformation", "GrantPermissions", "POST", "/GrantPermissions", {
          region: activeRegion,
          body: {
            Principal: { DataLakePrincipalIdentifier: val1.trim() },
            Resource: resource,
            Permissions: selectedPerms.length > 0 ? selectedPerms : ["SELECT"],
          },
          parseJson: true,
        });
        await qc.invalidateQueries({ queryKey: ["lf", "permissions"] });
      }
      notifySuccess("Saved");
      setCreateOpen(false);
      setVal1("");
      setVal2("");
      setTableInput("");
    } catch (e) {
      notifyError("Operation failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    setBusy(true);
    try {
      if (view === "locations" && selLoc?.ResourceArn) {
        await awsRest("lakeformation", "DeregisterResource", "POST", "/DeregisterResource", {
          region: activeRegion,
          body: { ResourceArn: selLoc.ResourceArn },
        });
        await qc.invalidateQueries({ queryKey: ["lf", "locations"] });
      } else if (view === "lf-tags" && selTag?.TagKey) {
        await awsRest("lakeformation", "DeleteLFTag", "POST", "/DeleteLFTag", {
          region: activeRegion,
          body: { TagKey: selTag.TagKey },
        });
        await qc.invalidateQueries({ queryKey: ["lf", "tags"] });
      } else if (view === "permissions" && selPerm) {
        await awsRest("lakeformation", "RevokePermissions", "POST", "/RevokePermissions", {
          region: activeRegion,
          body: { Principal: selPerm.Principal, Resource: selPerm.Resource, Permissions: selPerm.Permissions },
        });
        await qc.invalidateQueries({ queryKey: ["lf", "permissions"] });
      }
      notifySuccess("Removed");
      setDeleteOpen(false);
      clearSplitPanel();
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title={view === "locations" ? "Register location" : view === "lf-tags" ? "Add LF-Tag" : "Grant permissions"}
        description="Enforce fine-grained database, table, and LF-Tag data lake permissions."
        service="lakeformation"
        view={view}
        iconId="lakeformation"
        submitLabel="Save"
        loading={busy}
        submitDisabled={!val1.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreate()}
      >
        <Container header={<Header variant="h2">Details</Header>}>
          <SpaceBetween size="m">
            <FormField label={view === "locations" ? "S3 Resource ARN" : view === "lf-tags" ? "Tag key" : "Principal ARN"}>
              <Input
                value={val1}
                onChange={({ detail }) => setVal1(detail.value)}
                placeholder={
                  view === "locations"
                    ? "arn:aws:s3:::my-lake"
                    : view === "lf-tags"
                      ? "classification"
                      : "arn:aws:iam::<account-id>:role/Analyst"
                }
              />
            </FormField>
            <FormField label={view === "locations" ? "IAM Role ARN (optional)" : view === "lf-tags" ? "Values (comma-separated)" : "Glue database name"}>
              <Input
                value={val2}
                onChange={({ detail }) => setVal2(detail.value)}
                placeholder={view === "lf-tags" ? "public,confidential" : view === "permissions" ? "default" : ""}
              />
            </FormField>
            {view === "permissions" && (
              <>
                <FormField label="Table name (optional — leave blank for database-level grant)">
                  <Input value={tableInput} onChange={({ detail }) => setTableInput(detail.value)} placeholder="events" />
                </FormField>
                <FormField label="Permissions">
                  <Multiselect
                    selectedOptions={selectedPerms.map((p) => ({ label: p, value: p }))}
                    onChange={({ detail }) => setSelectedPerms(detail.selectedOptions.map((o) => o.value || "").filter(Boolean))}
                    options={PERM_OPTIONS}
                    placeholder="Select permissions"
                  />
                </FormField>
              </>
            )}
          </SpaceBetween>
        </Container>
      </AwsCreatePage>
    );
  }

  const deleteTargetName =
    view === "locations"
      ? selLoc?.ResourceArn
      : view === "lf-tags"
        ? selTag?.TagKey
        : selPerm
          ? `${selPerm.Principal?.DataLakePrincipalIdentifier || ""} (${formatLFResource(selPerm.Resource)})`
          : undefined;

  const confirmDeleteModal = (
    <AwsConfirmDeleteModal
      visible={deleteOpen}
      title={view === "permissions" ? "Revoke data permissions" : view === "locations" ? "Deregister location" : "Delete LF-Tag"}
      resourceType={view === "permissions" ? "permission grant" : view === "locations" ? "data lake location" : "LF-Tag"}
      resourceNames={deleteTargetName ? [deleteTargetName] : []}
      confirmLabel={view === "permissions" ? "Revoke" : "Delete"}
      loading={busy}
      onDismiss={() => setDeleteOpen(false)}
      onConfirm={() => void handleDelete()}
    />
  );

  if (view === "settings") {
    return (
      <SpaceBetween size="l">
        <Header
          variant="h1"
          info={<AwsInfoLink service="lakeformation" view={view} />}
          description="Configure data lake administrators and default IAM access control settings."
        >
          AWS Lake Formation
        </Header>
        {settingsQ.error && <AccessDeniedAlert error={settingsQ.error} />}
        <Container
          header={
            <Header
              variant="h2"
              actions={
                <Button variant="primary" loading={busy} onClick={() => void saveSettings()}>
                  Save settings
                </Button>
              }
            >
              Data lake settings
            </Header>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Data lake administrators (comma-separated ARNs)">
              <Input
                value={adminsText}
                onChange={({ detail }) => setAdminsText(detail.value)}
                placeholder="arn:aws:iam::<account-id>:role/Admin"
              />
            </FormField>
            <Checkbox checked={iamFallbackDB} onChange={({ detail }) => setIamFallbackDB(detail.checked)}>
              Use only IAM access control for new databases (IAM_ALLOWED_PRINCIPALS)
            </Checkbox>
            <Checkbox checked={iamFallbackTbl} onChange={({ detail }) => setIamFallbackTbl(detail.checked)}>
              Use only IAM access control for new tables (IAM_ALLOWED_PRINCIPALS)
            </Checkbox>
          </SpaceBetween>
        </Container>
      </SpaceBetween>
    );
  }

  const activeCol = view === "locations" ? locCol : view === "lf-tags" ? tagCol : permCol;
  const activeCount = view === "locations" ? locations.length : view === "lf-tags" ? lfTags.length : perms.length;
  const activeLoading = view === "locations" ? locsQ.isLoading : view === "lf-tags" ? tagsQ.isLoading : permsQ.isLoading;
  const activeError = view === "locations" ? locsQ.error : view === "lf-tags" ? tagsQ.error : permsQ.error;
  const activeTitle = view === "locations" ? "Data lake locations" : view === "lf-tags" ? "LF-Tags" : "Data permissions";

  return (
    <>
      {activeError && (
        <Box padding={{ bottom: "s" }}>
          <AccessDeniedAlert error={activeError} />
        </Box>
      )}
      <Table
        {...(activeCol.tableProps as Record<string, unknown>)}
        items={activeCol.tableProps.items as never[]}
        columnDefinitions={activeCol.tableProps.columnDefinitions as never[]}
        variant="full-page"
        stickyHeader
        loading={activeLoading}
        header={
          <Header
            variant="awsui-h1-sticky"
            counter={`(${activeCount})`}
            info={<AwsInfoLink service="lakeformation" view={view} />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" onClick={() => void qc.invalidateQueries({ queryKey: ["lf"] })} ariaLabel="Refresh" />
                <ButtonDropdown
                  disabled={activeCol.selectedItems.length === 0}
                  onItemClick={({ detail }) => {
                    if (detail.id === "delete") setDeleteOpen(true);
                  }}
                  items={[{ id: "delete", text: view === "permissions" ? "Revoke" : "Delete" }]}
                >
                  Actions
                </ButtonDropdown>
                <Button variant="primary" onClick={() => setCreateOpen(true)}>
                  {view === "locations" ? "Register location" : view === "lf-tags" ? "Add LF-Tag" : "Grant"}
                </Button>
              </SpaceBetween>
            }
          >
            {activeTitle}
          </Header>
        }
      />
      {confirmDeleteModal}
    </>
  );
}
