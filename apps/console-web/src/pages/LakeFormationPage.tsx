import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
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
interface LFPerm { Principal?: { DataLakePrincipalIdentifier?: string }; Permissions?: string[]; }
interface LFTag { TagKey?: string; TagValues?: string[]; }

export function LakeFormationPage() {
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view =
    route.view === "locations" ? "locations" : route.view === "permissions" ? "permissions" : route.view === "lf-tags" ? "lf-tags" : "settings";
  useLayoutContentType(view === "settings" ? "default" : "table");

  const settingsQ = useQuery({
    queryKey: ["lf", "settings", activeRegion],
    queryFn: () => awsRest<{ DataLakeSettings?: Record<string, unknown> }>("lakeformation", "GetDataLakeSettings", "POST", "/GetDataLakeSettings", { region: activeRegion, body: {}, parseJson: true }),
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

  const locations = useMemo(() => locsQ.data?.ResourceInfoList ?? [], [locsQ.data?.ResourceInfoList]);
  const perms = useMemo(() => permsQ.data?.PrincipalResourcePermissions ?? [], [permsQ.data?.PrincipalResourcePermissions]);
  const lfTags = useMemo(() => tagsQ.data?.LFTags ?? [], [tagsQ.data?.LFTags]);

  const locCols = useMemo<AwsColumnDef<LFResource>[]>(() => [
    { id: "arn", header: "S3 Resource ARN", alwaysVisible: true, cell: (r) => <AwsCopyableValue value={r.ResourceArn} copyLabel="ARN" /> },
    { id: "role", header: "IAM Role ARN", cell: (r) => <AwsCopyableValue value={r.RoleArn} copyLabel="role ARN" /> },
  ], []);
  const permCols = useMemo<AwsColumnDef<LFPerm>[]>(() => [
    { id: "p", header: "Principal", alwaysVisible: true, cell: (r) => r.Principal?.DataLakePrincipalIdentifier || "—" },
    { id: "perms", header: "Permissions", cell: (r) => (r.Permissions ?? []).join(", ") || "—" },
  ], []);
  const tagCols = useMemo<AwsColumnDef<LFTag>[]>(() => [
    { id: "k", header: "Tag key", alwaysVisible: true, cell: (r) => r.TagKey || "—" },
    { id: "v", header: "Tag values", cell: (r) => (r.TagValues ?? []).join(", ") || "—" },
  ], []);

  const locCol = useAwsCollection({ items: locations, columnDefinitions: locCols, trackBy: (r) => r.ResourceArn || "", storageKey: "lf.locs", selectionType: "single", emptyTitle: "No registered S3 locations" });
  const permCol = useAwsCollection({ items: perms, columnDefinitions: permCols, trackBy: (r) => `${r.Principal?.DataLakePrincipalIdentifier}-${(r.Permissions ?? []).join(",")}`, storageKey: "lf.perms", emptyTitle: "No Lake Formation permissions" });
  const tagCol = useAwsCollection({ items: lfTags, columnDefinitions: tagCols, trackBy: (r) => r.TagKey || "", storageKey: "lf.tags", selectionType: "single", emptyTitle: "No LF-Tags" });

  const [createOpen, setCreateOpen] = useState(false);
  const [val1, setVal1] = useState("");
  const [val2, setVal2] = useState("");
  const [busy, setBusy] = useState(false);

  const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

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
        await awsRest("lakeformation", "GrantPermissions", "POST", "/GrantPermissions", {
          region: activeRegion,
          body: {
            Principal: { DataLakePrincipalIdentifier: val1.trim() },
            Resource: { Database: { Name: val2.trim() || "default" } },
            Permissions: ["ALL"],
          },
          parseJson: true,
        });
        await qc.invalidateQueries({ queryKey: ["lf", "permissions"] });
      }
      notifySuccess("Saved");
      setCreateOpen(false);
      setVal1("");
      setVal2("");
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
      }
      notifySuccess("Deleted");
    } catch (e) {
      notifyError("Delete failed", errMsg(e));
    }
  };

  if (createOpen) {
    return (
      <AwsCreatePage
        title={view === "locations" ? "Register location" : view === "lf-tags" ? "Add LF-Tag" : "Grant permissions"}
        description="Managed over Floci Lake Formation and Glue Data Catalog."
        breadcrumbs={[{ text: "Lake Formation", href: "#lakeformation/settings" }, { text: view, href: `#lakeformation/${view}` }, { text: "Create", href: `#lakeformation/${view}` }]}
        submitText="Save"
        submitting={busy}
        disableSubmit={!val1.trim()}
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
              {(view === "locations" || view === "lf-tags") && (
                <Button disabled={(view === "locations" ? locCol : tagCol).selectedItems.length === 0} onClick={handleDelete}>Delete</Button>
              )}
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
        <Container header={<Header variant="h2">Data lake settings</Header>}>
          <Box variant="code">{JSON.stringify(settingsQ.data?.DataLakeSettings ?? {}, null, 2)}</Box>
        </Container>
      )}
      {view === "locations" && <Table {...locCol.tableProps} header={<Header variant="h2" counter={`(${locations.length})`}>Registered locations</Header>} loading={locsQ.isLoading} />}
      {view === "permissions" && <Table {...permCol.tableProps} header={<Header variant="h2" counter={`(${perms.length})`}>Data permissions</Header>} loading={permsQ.isLoading} />}
      {view === "lf-tags" && <Table {...tagCol.tableProps} header={<Header variant="h2" counter={`(${lfTags.length})`}>LF-Tags</Header>} loading={tagsQ.isLoading} />}
    </SpaceBetween>
  );
}
