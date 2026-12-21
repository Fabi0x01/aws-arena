import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Button from "@cloudscape-design/components/button";
import Checkbox from "@cloudscape-design/components/checkbox";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Multiselect from "@cloudscape-design/components/multiselect";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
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

interface LFResource { ResourceArn?: string; RoleArn?: string; }
interface LFPerm {
  Principal?: { DataLakePrincipalIdentifier?: string };
  Resource?: { Database?: { Name?: string }; Table?: { DatabaseName?: string; Name?: string }; LFTagPolicy?: { ResourceType?: string } };
  Permissions?: string[];
}
interface LFTag { TagKey?: string; TagValues?: string[]; }
interface LFSettings {
  DataLakeAdmins?: Array<{ DataLakePrincipalIdentifier?: string }>;
  CreateDatabaseDefaultPermissions?: Array<{ Principal?: { DataLakePrincipalIdentifier?: string }; Permissions?: string[] }>;
  CreateTableDefaultPermissions?: Array<{ Principal?: { DataLakePrincipalIdentifier?: string }; Permissions?: string[] }>;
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

export function LakeFormationPage() {
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view =
    route.view === "locations" ? "locations" : route.view === "permissions" ? "permissions" : route.view === "lf-tags" ? "lf-tags" : "settings";
  useLayoutContentType(view === "settings" ? "default" : "table");

  const settingsQ = useQuery({
    queryKey: ["lf", "settings", activeRegion],
    queryFn: () => awsRest<{ DataLakeSettings?: LFSettings }>("lakeformation", "GetDataLakeSettings", "POST", "/GetDataLakeSettings", { region: activeRegion, body: {}, parseJson: true }),
    enabled: view === "settings",
  });
  const locsQ = useQuery({
    queryKey: ["lf", "locations", activeRegion],
    queryFn: () => awsRest<{ ResourceInfoList?: LFResource[] }>("lakeformation", "ListResources", "POST", "/ListResources", { region: activeRegion, body: {}, parseJson: true }),
    enabled: view === "locations",
  });
  const permsQ = useQuery({
    queryKey: ["lf", "permissions", activeRegion],
    queryFn: () => awsRest<{ PrincipalResourcePermissions?: LFPerm[] }>("lakeformation", "ListPermissions", "POST", "/ListPermissions", { region: activeRegion, body: {}, parseJson: true }),
    enabled: view === "permissions",
  });
  const tagsQ = useQuery({
    queryKey: ["lf", "tags", activeRegion],
    queryFn: () => awsRest<{ LFTags?: LFTag[] }>("lakeformation", "ListLFTags", "POST", "/ListLFTags", { region: activeRegion, body: {}, parseJson: true }),
    enabled: view === "lf-tags",
  });

  const [adminsText, setAdminsText] = useState("");
  const [iamFallbackDB, setIamFallbackDB] = useState(true);
  const [iamFallbackTbl, setIamFallbackTbl] = useState(true);

  useEffect(() => {
    const s = settingsQ.data?.DataLakeSettings;
    if (!s) return;
    setAdminsText((s.DataLakeAdmins ?? []).map((a) => a.DataLakePrincipalIdentifier || "").filter(Boolean).join(", "));
    setIamFallbackDB((s.CreateDatabaseDefaultPermissions ?? []).some((p) => p.Principal?.DataLakePrincipalIdentifier === "IAM_ALLOWED_PRINCIPALS"));
    setIamFallbackTbl((s.CreateTableDefaultPermissions ?? []).some((p) => p.Principal?.DataLakePrincipalIdentifier === "IAM_ALLOWED_PRINCIPALS"));
  }, [settingsQ.data]);

  const locations = useMemo(() => locsQ.data?.ResourceInfoList ?? [], [locsQ.data?.ResourceInfoList]);
  const perms = useMemo(() => permsQ.data?.PrincipalResourcePermissions ?? [], [permsQ.data?.PrincipalResourcePermissions]);
  const lfTags = useMemo(() => tagsQ.data?.LFTags ?? [], [tagsQ.data?.LFTags]);

  const locCols = useMemo<AwsColumnDef<LFResource>[]>(() => [
    { id: "arn", header: "S3 Resource ARN", alwaysVisible: true, cell: (r) => <AwsCopyableValue value={r.ResourceArn} copyLabel="ARN" /> },
    { id: "role", header: "IAM Role ARN", cell: (r) => <AwsCopyableValue value={r.RoleArn} copyLabel="role ARN" /> },
  ], []);
  const permCols = useMemo<AwsColumnDef<LFPerm>[]>(() => [
    { id: "p", header: "Principal", alwaysVisible: true, cell: (r) => r.Principal?.DataLakePrincipalIdentifier || "—" },
    { id: "res", header: "Resource", cell: (r) => formatLFResource(r.Resource) },
    { id: "perms", header: "Permissions", cell: (r) => (r.Permissions ?? []).join(", ") || "—" },
  ], []);
  const tagCols = useMemo<AwsColumnDef<LFTag>[]>(() => [
    { id: "k", header: "Tag key", alwaysVisible: true, cell: (r) => r.TagKey || "—" },
    { id: "v", header: "Tag values", cell: (r) => (r.TagValues ?? []).join(", ") || "—" },
  ], []);

  const locCol = useAwsCollection({ items: locations, columnDefinitions: locCols, trackBy: (r) => r.ResourceArn || "", storageKey: "lf.locs", selectionType: "single", emptyTitle: "No registered S3 locations" });
  const permCol = useAwsCollection({ items: perms, columnDefinitions: permCols, trackBy: (r) => `${r.Principal?.DataLakePrincipalIdentifier}-${formatLFResource(r.Resource)}`, storageKey: "lf.perms", selectionType: "single", emptyTitle: "No Lake Formation permissions" });
  const tagCol = useAwsCollection({ items: lfTags, columnDefinitions: tagCols, trackBy: (r) => r.TagKey || "", storageKey: "lf.tags", selectionType: "single", emptyTitle: "No LF-Tags" });

  const [createOpen, setCreateOpen] = useState(false);
  const [val1, setVal1] = useState("");
  const [val2, setVal2] = useState("");
  const [tableInput, setTableInput] = useState("");
  const [selectedPerms, setSelectedPerms] = useState<string[]>(["SELECT"]);
  const [busy, setBusy] = useState(false);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

  const saveSettings = async () => {
    setBusy(true);
    try {
      const admins = adminsText.split(",").map((s) => s.trim()).filter(Boolean).map((id) => ({ DataLakePrincipalIdentifier: id }));
      await awsRest("lakeformation", "PutDataLakeSettings", "POST", "/PutDataLakeSettings", {
        region: activeRegion,
        body: {
          DataLakeSettings: {
            DataLakeAdmins: admins,
            CreateDatabaseDefaultPermissions: iamFallbackDB ? [{ Principal: { DataLakePrincipalIdentifier: "IAM_ALLOWED_PRINCIPALS" }, Permissions: ["ALL"] }] : [],
            CreateTableDefaultPermissions: iamFallbackTbl ? [{ Principal: { DataLakePrincipalIdentifier: "IAM_ALLOWED_PRINCIPALS" }, Permissions: ["ALL"] }] : [],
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
    try {
      if (view === "locations" && locCol.selectedItems[0]?.ResourceArn) {
        await awsRest("lakeformation", "DeregisterResource", "POST", "/DeregisterResource", { region: activeRegion, body: { ResourceArn: locCol.selectedItems[0].ResourceArn } });
        await qc.invalidateQueries({ queryKey: ["lf", "locations"] });
      } else if (view === "lf-tags" && tagCol.selectedItems[0]?.TagKey) {
        await awsRest("lakeformation", "DeleteLFTag", "POST", "/DeleteLFTag", { region: activeRegion, body: { TagKey: tagCol.selectedItems[0].TagKey } });
        await qc.invalidateQueries({ queryKey: ["lf", "tags"] });
      } else if (view === "permissions" && permCol.selectedItems[0]) {
        const p = permCol.selectedItems[0];
        await awsRest("lakeformation", "RevokePermissions", "POST", "/RevokePermissions", {
          region: activeRegion,
          body: { Principal: p.Principal, Resource: p.Resource, Permissions: p.Permissions },
        });
        await qc.invalidateQueries({ queryKey: ["lf", "permissions"] });
      }
      notifySuccess("Removed");
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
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
        onSubmit={handleCreate}
      >
        <Container header={<Header variant="h2">Details</Header>}>
          <SpaceBetween size="m">
            <FormField label={view === "locations" ? "S3 Resource ARN" : view === "lf-tags" ? "Tag key" : "Principal ARN"}>
              <Input value={val1} onChange={({ detail }) => setVal1(detail.value)} placeholder={view === "locations" ? "arn:aws:s3:::my-lake" : view === "lf-tags" ? "classification" : "arn:aws:iam::111111111111:role/Analyst"} />
            </FormField>
            <FormField label={view === "locations" ? "IAM Role ARN (optional)" : view === "lf-tags" ? "Values (comma-separated)" : "Glue database name"}>
              <Input value={val2} onChange={({ detail }) => setVal2(detail.value)} placeholder={view === "lf-tags" ? "public,confidential" : view === "permissions" ? "default" : ""} />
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

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="lakeformation" view={view} />}
        actions={
          view !== "settings" ? (
            <SpaceBetween direction="horizontal" size="xs">
              <Button iconName="refresh" onClick={() => void qc.invalidateQueries({ queryKey: ["lf"] })} ariaLabel="Refresh" />
              <Button disabled={(view === "locations" ? locCol : view === "lf-tags" ? tagCol : permCol).selectedItems.length === 0} onClick={handleDelete}>
                {view === "permissions" ? "Revoke" : "Delete"}
              </Button>
              <Button variant="primary" onClick={() => setCreateOpen(true)}>
                {view === "locations" ? "Register location" : view === "lf-tags" ? "Add LF-Tag" : "Grant"}
              </Button>
            </SpaceBetween>
          ) : undefined
        }
      >
        <SpaceBetween direction="horizontal" size="xs" alignItems="center">
          <ServiceIcon id="lakeformation" size="md" />
          <span>AWS Lake Formation</span>
        </SpaceBetween>
      </Header>
      {settingsQ.error && view === "settings" && <AccessDeniedAlert error={settingsQ.error} />}
      {locsQ.error && view === "locations" && <AccessDeniedAlert error={locsQ.error} />}
      {permsQ.error && view === "permissions" && <AccessDeniedAlert error={permsQ.error} />}
      {tagsQ.error && view === "lf-tags" && <AccessDeniedAlert error={tagsQ.error} />}
      {view === "settings" && (
        <Container
          header={
            <Header variant="h2" actions={<Button variant="primary" loading={busy} onClick={saveSettings}>Save settings</Button>}>
              Data lake settings
            </Header>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Data lake administrators (comma-separated ARNs)">
              <Input value={adminsText} onChange={({ detail }) => setAdminsText(detail.value)} placeholder="arn:aws:iam::111111111111:role/Admin" />
            </FormField>
            <Checkbox checked={iamFallbackDB} onChange={({ detail }) => setIamFallbackDB(detail.checked)}>
              Use only IAM access control for new databases (IAM_ALLOWED_PRINCIPALS)
            </Checkbox>
            <Checkbox checked={iamFallbackTbl} onChange={({ detail }) => setIamFallbackTbl(detail.checked)}>
              Use only IAM access control for new tables (IAM_ALLOWED_PRINCIPALS)
            </Checkbox>
          </SpaceBetween>
        </Container>
      )}
      {view === "locations" && <Table {...locCol.tableProps} header={<Header variant="h2" counter={`(${locations.length})`}>Registered locations</Header>} loading={locsQ.isLoading} />}
      {view === "permissions" && <Table {...permCol.tableProps} header={<Header variant="h2" counter={`(${perms.length})`}>Data permissions</Header>} loading={permsQ.isLoading} />}
      {view === "lf-tags" && <Table {...tagCol.tableProps} header={<Header variant="h2" counter={`(${lfTags.length})`}>LF-Tags</Header>} loading={tagsQ.isLoading} />}
    </SpaceBetween>
  );
}
