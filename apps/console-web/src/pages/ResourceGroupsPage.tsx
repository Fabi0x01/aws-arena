import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import { awsJson, awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { useResourceCollection } from "../components/ResourceTable";
import { useConsole, useFlash } from "../context/ConsoleContext";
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
  const { route, activeRegion } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "tag-editor" ? "tag-editor" : "groups";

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

  const groupsCol = useResourceCollection({ items: groupsQ.data?.Groups ?? [], filterText: (g) => `${g.Name} ${g.Description || ""}`, resetKey: view });
  const tagsCol = useResourceCollection({ items: tagsQ.data?.ResourceTagMappingList ?? [], filterText: (r) => `${r.ResourceARN} ${(r.Tags ?? []).map((t) => `${t.Key}=${t.Value}`).join(" ")}`, resetKey: view });

  const [createOpen, setCreateOpen] = useState(false);
  const [gName, setGName] = useState("");
  const [tagKey, setTagKey] = useState("env");
  const [tagVal, setTagVal] = useState("prod");
  const [busy, setBusy] = useState(false);

  const handleCreateGroup = async () => {
    setBusy(true);
    try {
      const qStr = JSON.stringify({
        ResourceTypeFilters: ["AWS::AllSupported"],
        TagFilters: [{ Key: tagKey.trim(), Values: [tagVal.trim()] }],
      });
      await awsRest("resource-groups", "CreateGroup", "POST", "/groups", {
        body: { Name: gName.trim(), ResourceQuery: { Type: "TAG_FILTERS_1_0", Query: qStr } },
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

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        description="Organize and tag AWS resources across services."
        actions={
          view === "groups" ? (
            <Button variant="primary" onClick={() => setCreateOpen(true)}>Create group</Button>
          ) : (
            <Button iconName="refresh" onClick={() => void tagsQ.refetch()}>Refresh</Button>
          )
        }
      >
        <SpaceBetween direction="horizontal" size="xs">
          <ServiceIcon id="resource-groups" size="sm" />
          <span>{view === "groups" ? "Resource Groups" : "Tag Editor"}</span>
        </SpaceBetween>
      </Header>

      {activeErr && <AccessDeniedAlert error={activeErr} />}

      {view === "groups" ? (
        <Table
          loading={groupsQ.isLoading}
          items={groupsCol.pageItems}
          trackBy="GroupArn"
          filter={groupsCol.filterControl("Filter groups")}
          pagination={groupsCol.paginationControl()}
          preferences={groupsCol.preferencesControl()}
          empty={<Box textAlign="center" color="text-body-secondary">No resource groups created.</Box>}
          columnDefinitions={[
            { id: "name", header: "Group name", cell: (g) => g.Name },
            { id: "desc", header: "Description", cell: (g) => g.Description || "—" },
            { id: "arn", header: "ARN", cell: (g) => g.GroupArn },
          ]}
        />
      ) : (
        <Table
          loading={tagsQ.isLoading}
          items={tagsCol.pageItems}
          trackBy="ResourceARN"
          filter={tagsCol.filterControl("Filter resources or tags")}
          pagination={tagsCol.paginationControl()}
          preferences={tagsCol.preferencesControl()}
          empty={<Box textAlign="center" color="text-body-secondary">No tagged resources found.</Box>}
          columnDefinitions={[
            { id: "arn", header: "Resource ARN", cell: (r) => r.ResourceARN },
            {
              id: "tags",
              header: "Tags",
              cell: (r) => (
                <SpaceBetween direction="horizontal" size="xxs">
                  {(r.Tags ?? []).map((t) => <Badge key={`${t.Key}=${t.Value}`} color="blue">{t.Key}={t.Value}</Badge>)}
                </SpaceBetween>
              ),
            },
          ]}
        />
      )}

      {createOpen && (
        <Modal
          visible
          onDismiss={() => setCreateOpen(false)}
          header="Create tag-based resource group"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button variant="link" onClick={() => setCreateOpen(false)}>Cancel</Button>
                <Button variant="primary" loading={busy} disabled={!gName.trim()} onClick={() => void handleCreateGroup()}>Create group</Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Group name"><Input value={gName} onChange={({ detail }) => setGName(detail.value)} placeholder="prod-workloads" /></FormField>
            <FormField label="Tag key"><Input value={tagKey} onChange={({ detail }) => setTagKey(detail.value)} /></FormField>
            <FormField label="Tag value"><Input value={tagVal} onChange={({ detail }) => setTagVal(detail.value)} /></FormField>
          </SpaceBetween>
        </Modal>
      )}
    </SpaceBetween>
  );
}
