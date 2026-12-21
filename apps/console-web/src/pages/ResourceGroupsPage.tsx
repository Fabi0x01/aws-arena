import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Badge from "@cloudscape-design/components/badge";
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
import { awsJson, awsRest } from "../awsClient";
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

interface TagRow {
  ResourceARN: string;
  Tags?: Array<{ Key: string; Value: string }>;
}

interface GroupRow {
  GroupArn: string;
  Name: string;
  Description?: string;
}

export function ResourceGroupsPage() {
  const { route, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "tag-editor" ? "tag-editor" : "groups";
  useLayoutContentType("table");

  const groupsQ = useQuery({
    queryKey: ["resource-groups", "groups", activeRegion],
    queryFn: () => awsRest<{ Groups?: GroupRow[] }>("resource-groups", "ListGroups", "POST", "/groups-list", { body: {}, region: activeRegion, parseJson: true }),
    enabled: view === "groups",
  });
  const tagsQ = useQuery({
    queryKey: ["resource-groups", "tags", activeRegion],
    queryFn: () => awsJson<{ ResourceTagMappingList?: TagRow[] }>("tagging", "ResourceGroupsTaggingAPI_20170126", "GetResources", {}, "1.1", activeRegion),
    enabled: view === "tag-editor",
  });

  const selectRef = useRef<{
    group?: (items: readonly GroupRow[]) => void;
    tag?: (items: readonly TagRow[]) => void;
  }>({});

  const groupColumns = useMemo<AwsColumnDef<GroupRow>[]>(
    () => [
      { id: "name", header: "Group name", alwaysVisible: true, sortValue: (g) => g.Name, cell: (g) => <Link onFollow={() => selectRef.current.group?.([g])}>{g.Name}</Link> },
      { id: "desc", header: "Description", sortValue: (g) => g.Description || "", cell: (g) => g.Description || "—" },
      { id: "arn", header: "ARN", sortValue: (g) => g.GroupArn, cell: (g) => <AwsCopyableValue value={g.GroupArn} copyLabel="Group ARN" /> },
    ],
    [],
  );

  const tagColumns = useMemo<AwsColumnDef<TagRow>[]>(
    () => [
      { id: "arn", header: "Resource ARN", alwaysVisible: true, sortValue: (r) => r.ResourceARN, cell: (r) => <AwsCopyableValue value={r.ResourceARN} copyLabel="Resource ARN" onFollow={() => selectRef.current.tag?.([r])} /> },
      {
        id: "tags",
        header: "Tags",
        sortValue: (r) => (r.Tags ?? []).length,
        cell: (r) => (
          <SpaceBetween direction="horizontal" size="xxs">
            {(r.Tags ?? []).map((t) => <Badge key={`${t.Key}=${t.Value}`} color="blue">{t.Key}={t.Value}</Badge>)}
          </SpaceBetween>
        ),
      },
    ],
    [],
  );

  const groupsCol = useAwsCollection<GroupRow>({
    items: groupsQ.data?.Groups ?? [],
    columnDefinitions: groupColumns,
    trackBy: (g) => g.GroupArn,
    storageKey: "resource-groups.groups",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter groups",
    filteringProperties: [
      { key: "name", propertyLabel: "Group name", getValue: (g) => g.Name },
      { key: "description", propertyLabel: "Description", getValue: (g) => g.Description },
    ],
    resetKey: `${activeRegion}-${view}`,
    stickyHeader: false,
    loading: groupsQ.isLoading,
    emptyTitle: "No resource groups",
    emptySubtitle: "No resource groups created.",
    emptyAction: <Button variant="primary" onClick={() => setCreateOpen(true)}>Create group</Button>,
    tableLabel: "Resource groups",
  });

  const tagsCol = useAwsCollection<TagRow>({
    items: tagsQ.data?.ResourceTagMappingList ?? [],
    columnDefinitions: tagColumns,
    trackBy: (r) => r.ResourceARN,
    storageKey: "resource-groups.tag-editor",
    selectionType: "multi",
    filterMode: "property",
    filteringPlaceholder: "Filter resources or tags",
    filteringProperties: [
      { key: "arn", propertyLabel: "Resource ARN", getValue: (r) => r.ResourceARN },
    ],
    extractTags: (r) => Object.fromEntries((r.Tags ?? []).map((t) => [t.Key, t.Value])),
    resetKey: `${activeRegion}-${view}`,
    stickyHeader: false,
    loading: tagsQ.isLoading,
    emptyTitle: "No tagged resources",
    emptySubtitle: "No tagged resources found.",
    tableLabel: "Tagged resources",
  });

  selectRef.current = { group: groupsCol.setSelectedItems, tag: tagsCol.setSelectedItems };

  const [createOpen, setCreateOpen] = useState(false);
  const [deleteGroupsModal, setDeleteGroupsModal] = useState<GroupRow[] | null>(null);
  const [gName, setGName] = useState("");
  const [queryType, setQueryType] = useState<"TAG_FILTERS_1_0" | "CLOUDFORMATION_STACK_1_0">("TAG_FILTERS_1_0");
  const [stackIdent, setStackIdent] = useState("");
  const [tagKey, setTagKey] = useState("env");
  const [tagVal, setTagVal] = useState("prod");
  const [memberArn, setMemberArn] = useState("");
  const [groupMembers, setGroupMembers] = useState<Array<{ ResourceArn: string; ResourceType: string }>>([]);
  const [editTagKey, setEditTagKey] = useState("");
  const [editTagVal, setEditTagVal] = useState("");
  const [busy, setBusy] = useState(false);

  const loadGroupMembers = async (name: string) => {
    try {
      const res = await awsRest<{ ResourceIdentifiers?: Array<{ ResourceArn: string; ResourceType: string }> }>(
        "resource-groups", "ListGroupResources", "POST", "/list-group-resources",
        { body: { Group: name }, region: activeRegion, parseJson: true },
      );
      setGroupMembers(res.ResourceIdentifiers ?? []);
    } catch {
      setGroupMembers([]);
    }
  };

  useEffect(() => {
    if (view === "groups" && groupsCol.selectedItems.length === 1) {
      void loadGroupMembers(groupsCol.selectedItems[0].Name);
    } else {
      setGroupMembers([]);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, groupsCol.selectedItems, activeRegion]);

  useEffect(() => {
    if (view === "groups") {
      if (groupsCol.selectedItems.length !== 1) { clearSplitPanel(); return; }
      const g = groupsCol.selectedItems[0];
      setSplitPanel({
        header: `Resource group: ${g.Name}`,
        content: (
          <SpaceBetween size="m">
            <KeyValuePairs
              columns={2}
              items={[
                { label: "Name", value: g.Name },
                { label: "ARN", value: <AwsCopyableValue value={g.GroupArn} copyLabel="Group ARN" /> },
                { label: "Description", value: g.Description || "—" },
              ]}
            />
            <SpaceBetween direction="horizontal" size="xs">
              <Input ariaLabel="Explicit member ARN" value={memberArn} onChange={({ detail }) => setMemberArn(detail.value)} placeholder="arn:aws:s3:::my-bucket" />
              <Button
                disabled={busy || !memberArn.trim()}
                onClick={async () => {
                  setBusy(true);
                  try {
                    await awsRest("resource-groups", "GroupResources", "POST", "/group-resources", {
                      body: { Group: g.Name, ResourceArns: [memberArn.trim()] },
                      region: activeRegion,
                      parseJson: true,
                    });
                    setMemberArn("");
                    notifySuccess("Added resource to group");
                    await loadGroupMembers(g.Name);
                  } catch (e) {
                    notifyError("Add resource failed", String(e));
                  } finally {
                    setBusy(false);
                  }
                }}
              >
                Add ARN
              </Button>
            </SpaceBetween>
            <Table
              variant="embedded"
              items={groupMembers}
              trackBy="ResourceArn"
              columnDefinitions={[
                { id: "arn", header: "Resource ARN", cell: (m) => <AwsCopyableValue value={m.ResourceArn} copyLabel="Resource ARN" /> },
                { id: "type", header: "Type", cell: (m) => m.ResourceType },
                {
                  id: "rm",
                  header: "Action",
                  cell: (m) => (
                    <Button
                      variant="inline-link"
                      disabled={busy}
                      onClick={async () => {
                        setBusy(true);
                        try {
                          await awsRest("resource-groups", "UngroupResources", "POST", "/ungroup-resources", {
                            body: { Group: g.Name, ResourceArns: [m.ResourceArn] },
                            region: activeRegion,
                            parseJson: true,
                          });
                          await loadGroupMembers(g.Name);
                        } catch (e) {
                          notifyError("Remove failed", String(e));
                        } finally {
                          setBusy(false);
                        }
                      }}
                    >
                      Remove
                    </Button>
                  ),
                },
              ]}
              empty={<Box color="text-body-secondary">No resources in group.</Box>}
            />
          </SpaceBetween>
        ),
      });
    } else {
      if (tagsCol.selectedItems.length !== 1) { clearSplitPanel(); return; }
      const r = tagsCol.selectedItems[0];
      setSplitPanel({
        header: `Resource tags`,
        content: (
          <SpaceBetween size="s">
            <KeyValuePairs columns={1} items={[{ label: "Resource ARN", value: <AwsCopyableValue value={r.ResourceARN} copyLabel="Resource ARN" /> }]} />
            <SpaceBetween direction="horizontal" size="xs">
              {(r.Tags ?? []).map((t) => (
                <SpaceBetween key={`${t.Key}=${t.Value}`} direction="horizontal" size="xxs">
                  <Badge color="blue">{t.Key}={t.Value}</Badge>
                  <Button
                    variant="inline-link"
                    disabled={busy}
                    onClick={async () => {
                      setBusy(true);
                      try {
                        await awsJson("tagging", "ResourceGroupsTaggingAPI_20170126", "UntagResources", {
                          ResourceARNList: [r.ResourceARN],
                          TagKeys: [t.Key],
                        }, "1.1", activeRegion);
                        notifySuccess(`Removed tag ${t.Key}`);
                        await tagsQ.refetch();
                      } catch (e) {
                        notifyError("Untag failed", String(e));
                      } finally {
                        setBusy(false);
                      }
                    }}
                  >
                    ×
                  </Button>
                </SpaceBetween>
              ))}
            </SpaceBetween>
            <SpaceBetween direction="horizontal" size="xs">
              <Input ariaLabel="Tag key" value={editTagKey} onChange={({ detail }) => setEditTagKey(detail.value)} placeholder="Key" />
              <Input ariaLabel="Tag value" value={editTagVal} onChange={({ detail }) => setEditTagVal(detail.value)} placeholder="Value" />
              <Button
                disabled={busy || !editTagKey.trim()}
                onClick={async () => {
                  setBusy(true);
                  try {
                    await awsJson("tagging", "ResourceGroupsTaggingAPI_20170126", "TagResources", {
                      ResourceARNList: [r.ResourceARN],
                      Tags: { [editTagKey.trim()]: editTagVal },
                    }, "1.1", activeRegion);
                    setEditTagKey("");
                    setEditTagVal("");
                    notifySuccess("Saved tag");
                    await tagsQ.refetch();
                  } catch (e) {
                    notifyError("Tag failed", String(e));
                  } finally {
                    setBusy(false);
                  }
                }}
              >
                Add tag
              </Button>
            </SpaceBetween>
          </SpaceBetween>
        ),
      });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, groupsCol.selectedItems, tagsCol.selectedItems, groupMembers, memberArn, editTagKey, editTagVal, busy, setSplitPanel, clearSplitPanel]);

  const handleCreateGroup = async () => {
    setBusy(true);
    try {
      const qStr = queryType === "CLOUDFORMATION_STACK_1_0"
        ? JSON.stringify({ StackIdentifier: stackIdent.trim(), ResourceTypeFilters: ["AWS::AllSupported"] })
        : JSON.stringify({
            ResourceTypeFilters: ["AWS::AllSupported"],
            TagFilters: [{ Key: tagKey.trim(), Values: [tagVal.trim()] }],
          });
      await awsRest("resource-groups", "CreateGroup", "POST", "/groups", {
        body: { Name: gName.trim(), ResourceQuery: { Type: queryType, Query: qStr } },
        region: activeRegion,
        parseJson: true,
      });
      notifySuccess(`Created resource group ${gName.trim()}`);
      setCreateOpen(false);
      setGName("");
      qc.invalidateQueries({ queryKey: ["resource-groups"] });
    } catch (e) {
      notifyError("Create group failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const activeErr = view === "groups" ? groupsQ.error : tagsQ.error;

  if (createOpen) {
    return (
      <AwsCreatePage
        title="Create tag-based resource group"
        description="Group AWS resources across services by tag key and value."
        service="resource-groups"
        view="groups"
        iconId="resource-groups"
        submitLabel="Create group"
        loading={busy}
        submitDisabled={!gName.trim()}
        onCancel={() => setCreateOpen(false)}
        onSubmit={() => void handleCreateGroup()}
      >
        <Container header={<Header variant="h2">Grouping criteria &amp; details</Header>}>
          <SpaceBetween size="m">
            <FormField label="Group name">
              <Input value={gName} onChange={({ detail }) => setGName(detail.value)} placeholder="prod-workloads" />
            </FormField>
            <FormField label="Query type">
              <Select
                selectedOption={{ value: queryType, label: queryType === "CLOUDFORMATION_STACK_1_0" ? "CloudFormation stack based" : "Tag based" }}
                onChange={({ detail }) =>
                  setQueryType(detail.selectedOption.value === "CLOUDFORMATION_STACK_1_0" ? "CLOUDFORMATION_STACK_1_0" : "TAG_FILTERS_1_0")
                }
                options={[
                  { value: "TAG_FILTERS_1_0", label: "Tag based" },
                  { value: "CLOUDFORMATION_STACK_1_0", label: "CloudFormation stack based" },
                ]}
              />
            </FormField>
            {queryType === "CLOUDFORMATION_STACK_1_0" ? (
              <FormField label="CloudFormation stack name or ARN">
                <Input value={stackIdent} onChange={({ detail }) => setStackIdent(detail.value)} placeholder="my-app-stack" />
              </FormField>
            ) : (
              <>
                <FormField label="Tag key">
                  <Input value={tagKey} onChange={({ detail }) => setTagKey(detail.value)} />
                </FormField>
                <FormField label="Tag value">
                  <Input value={tagVal} onChange={({ detail }) => setTagVal(detail.value)} />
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
      {activeErr && <AccessDeniedAlert error={activeErr} />}

      {view === "groups" ? (
        <Table<GroupRow>
          {...groupsCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={groupsCol.headerCounter}
              info={<AwsInfoLink service="resource-groups" view="groups" />}
              description="Organize and tag AWS resources across services."
              actions={
                <SpaceBetween direction="horizontal" size="xs">
                  <Button iconName="refresh" onClick={() => void groupsQ.refetch()} />
                  <ButtonDropdown
                    disabled={groupsCol.selectedItems.length === 0 || busy}
                    onItemClick={({ detail }) => {
                      if (detail.id === "delete") setDeleteGroupsModal([...groupsCol.selectedItems]);
                    }}
                    items={[{ id: "delete", text: groupsCol.selectedItems.length > 1 ? `Delete (${groupsCol.selectedItems.length})` : "Delete" }]}
                  >
                    Actions
                  </ButtonDropdown>
                  <Button variant="primary" onClick={() => setCreateOpen(true)}>Create group</Button>
                </SpaceBetween>
              }
            >
              <SpaceBetween direction="horizontal" size="xs">
                <ServiceIcon id="resource-groups" size="sm" />
                <span>Resource Groups</span>
              </SpaceBetween>
            </Header>
          }
        />
      ) : (
        <Table<TagRow>
          {...tagsCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={tagsCol.headerCounter}
              info={<AwsInfoLink service="resource-groups" view="tag-editor" />}
              description="Organize and tag AWS resources across services."
              actions={<Button iconName="refresh" onClick={() => void tagsQ.refetch()}>Refresh</Button>}
            >
              <SpaceBetween direction="horizontal" size="xs">
                <ServiceIcon id="resource-groups" size="sm" />
                <span>Tag Editor</span>
              </SpaceBetween>
            </Header>
          }
        />
      )}

      <AwsConfirmDeleteModal
        visible={deleteGroupsModal !== null}
        title={`Delete resource group${(deleteGroupsModal?.length ?? 0) === 1 ? "" : "s"}`}
        resourceType="resource group"
        resourceNames={(deleteGroupsModal ?? []).map((g) => g.Name)}
        confirmWord={(deleteGroupsModal?.length ?? 0) === 1 ? deleteGroupsModal![0].Name : "delete"}
        loading={busy}
        onDismiss={() => setDeleteGroupsModal(null)}
        onConfirm={async () => {
          const items = deleteGroupsModal ?? [];
          if (items.length === 0) return;
          setBusy(true);
          try {
            for (const g of items) {
              await awsRest("resource-groups", "DeleteGroup", "POST", "/delete-group", {
                body: { GroupName: g.Name },
                region: activeRegion,
              });
            }
            notifySuccess(`Deleted ${items.length} resource group(s)`);
            groupsCol.setSelectedItems([]);
            setDeleteGroupsModal(null);
            qc.invalidateQueries({ queryKey: ["resource-groups"] });
          } catch (e) {
            notifyError("Delete group failed", e instanceof Error ? e.message : String(e));
          } finally {
            setBusy(false);
          }
        }}
      />
    </SpaceBetween>
  );
}
