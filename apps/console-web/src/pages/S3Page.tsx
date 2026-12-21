import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import BreadcrumbGroup from "@cloudscape-design/components/breadcrumb-group";
import Button from "@cloudscape-design/components/button";
import ButtonDropdown from "@cloudscape-design/components/button-dropdown";
import Checkbox from "@cloudscape-design/components/checkbox";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
import Form from "@cloudscape-design/components/form";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import RadioGroup from "@cloudscape-design/components/radio-group";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Textarea from "@cloudscape-design/components/textarea";
import Toggle from "@cloudscape-design/components/toggle";
import { apiGet, apiPost } from "../api";
import { awsRest, escapeS3KeyPath, escapeXml, extractXmlFirst, prettyJson, utf8ToBase64 } from "../awsClient";
import {
  AwsConfirmDeleteModal,
  AwsCopyableValue,
  AwsInfoLink,
  AwsTagsEditor,
  useAwsCollection,
  type AwsColumnDef,
  type AwsTagItem,
} from "../components/aws";
import { ResourceLabel } from "../components/ResourceTable";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";
import { S3TablesView } from "./s3/S3TablesView";
import { S3VectorsView } from "./s3/S3VectorsView";

interface S3ObjectItem {
  Key: string;
  LastModified?: string;
  ETag?: string;
  Size?: string;
}

interface S3VersionItem {
  Key: string;
  VersionId: string;
  IsLatest: string;
  LastModified?: string;
  Size?: string;
}

interface S3ConfigResp {
  versioning_xml?: string;
  encryption_xml?: string;
  public_access_block_xml?: string;
  cors_xml?: string;
  lifecycle_xml?: string;
  tagging_xml?: string;
  errors?: Record<string, string>;
}

interface S3ObjectMetaResp {
  key: string;
  headers: Record<string, string>;
  tags: Array<{ Key: string; Value: string }>;
  tags_error?: string;
}

const DEFAULT_BUCKET_POLICY = prettyJson({
  Version: "2012-10-17",
  Statement: [
    {
      Sid: "AllowRead",
      Effect: "Allow",
      Principal: { AWS: "*" },
      Action: ["s3:GetObject"],
      Resource: "arn:aws:s3:::BUCKET_NAME/*",
    },
  ],
});

const DEFAULT_CORS_XML = `<CORSConfiguration>
  <CORSRule>
    <AllowedOrigin>*</AllowedOrigin>
    <AllowedMethod>GET</AllowedMethod>
    <AllowedMethod>HEAD</AllowedMethod>
    <AllowedHeader>*</AllowedHeader>
  </CORSRule>
</CORSConfiguration>`;

const escXml = escapeXml;

interface S3BucketRow {
  Name: string;
  CreationDate?: string;
}

function parseBuckets(xml: string): S3BucketRow[] {
  if (!xml) return [];
  const doc = new DOMParser().parseFromString(xml, "text/xml");
  return Array.from(doc.querySelectorAll("Bucket"))
    .map((el) => ({
      Name: el.querySelector("Name")?.textContent?.trim() || "",
      CreationDate: el.querySelector("CreationDate")?.textContent?.trim() || undefined,
    }))
    .filter((b) => Boolean(b.Name));
}

function getObjectTypeLabel(key: string): string {
  if (key.endsWith("/")) return "Folder";
  const base = key.split("/").pop() || key;
  const dot = base.lastIndexOf(".");
  if (dot <= 0 || dot === base.length - 1) return "File";
  return base.slice(dot + 1).toLowerCase();
}

function parseTagXML(xml?: string): Array<{ Key: string; Value: string }> {
  if (!xml) return [];
  const doc = new DOMParser().parseFromString(xml, "text/xml");
  return Array.from(doc.querySelectorAll("Tag")).map((el) => ({
    Key: el.querySelector("Key")?.textContent || "",
    Value: el.querySelector("Value")?.textContent || "",
  })).filter((t) => t.Key);
}

function parseLifecycleXML(xml?: string): Array<{ id: string; prefix: string; days: string; status: string }> {
  if (!xml) return [];
  const doc = new DOMParser().parseFromString(xml, "text/xml");
  return Array.from(doc.querySelectorAll("Rule")).map((el) => ({
    id: el.querySelector("ID")?.textContent || "rule",
    prefix: el.querySelector("Filter > Prefix")?.textContent || el.querySelector("Prefix")?.textContent || "",
    days: el.querySelector("Expiration > Days")?.textContent || "—",
    status: el.querySelector("Status")?.textContent || "Enabled",
  }));
}

export function S3Page() {
  const { route, navigate, regions, activeRegion, setSplitPanel, clearSplitPanel } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const activeBucket = route.resourceId;

  const [prefix, setPrefix] = useState("");
  const [showVersions, setShowVersions] = useState(false);
  const [createBucketMode, setCreateBucketMode] = useState(false);

  // Dedicated Create bucket form state
  const [bucketName, setBucketName] = useState("");
  const [createRegion, setCreateRegion] = useState(activeRegion || regions[0] || "us-east-1");
  const [createPab, setCreatePab] = useState({
    blockAcls: true,
    ignoreAcls: true,
    blockPol: true,
    restrictPub: true,
  });
  const [createVersioning, setCreateVersioning] = useState<"disabled" | "enabled">("disabled");
  const [createEncryption, setCreateEncryption] = useState<"AES256" | "aws:kms">("AES256");
  const [createTags, setCreateTags] = useState<AwsTagItem[]>([]);

  // Delete / Empty confirmation modals
  const [emptyBucketModal, setEmptyBucketModal] = useState<string | null>(null);
  const [deleteBucketModal, setDeleteBucketModal] = useState<string | null>(null);
  const [deleteObjectsModal, setDeleteObjectsModal] = useState<string[] | null>(null);

  // Upload / Folder / Presign
  const [uploadOpen, setUploadOpen] = useState(false);
  const [folderOpen, setFolderOpen] = useState(false);
  const [folderName, setFolderName] = useState("");
  const [objKey, setObjKey] = useState("");
  const [objText, setObjText] = useState("");
  const [objFileB64, setObjFileB64] = useState<string | null>(null);
  const [objContentType, setObjContentType] = useState("text/plain");
  const [presignModal, setPresignModal] = useState<{ key: string; url: string; expiresAt: string } | null>(null);
  const [presignSecs, setPresignSecs] = useState("3600");

  // Bucket config drafts
  const [policyDraft, setPolicyDraft] = useState("");
  const [corsDraft, setCorsDraft] = useState(DEFAULT_CORS_XML);
  const [sseAlgo, setSseAlgo] = useState("AES256");
  const [bTagKey, setBTagKey] = useState("");
  const [notifArn, setNotifArn] = useState("");
  const [notifEvent, setNotifEvent] = useState("s3:ObjectCreated:*");
  const [notifPrefix, setNotifPrefix] = useState("");
  const [bTagVal, setBTagVal] = useState("");
  const [oTagKey, setOTagKey] = useState("");
  const [oTagVal, setOTagVal] = useState("");
  const [lcId, setLcId] = useState("expire-logs");
  const [lcPrefix, setLcPrefix] = useState("logs/");
  const [lcDays, setLcDays] = useState("30");
  const [pab, setPab] = useState({ blockAcls: false, ignoreAcls: false, blockPol: false, restrictPub: false });
  const [busy, setBusy] = useState(false);

  useLayoutContentType(activeBucket ? "default" : createBucketMode ? "form" : "table");

  const bucketsQ = useQuery({
    queryKey: ["s3-buckets"],
    queryFn: () => apiGet<{ xml: string }>("/api/console/s3/buckets"),
  });
  const buckets = useMemo(() => parseBuckets(bucketsQ.data?.xml || ""), [bucketsQ.data]);

  const bucketColumns = useMemo<AwsColumnDef<S3BucketRow>[]>(
    () => [
      {
        id: "name",
        header: "Name",
        alwaysVisible: true,
        sortValue: (b) => b.Name,
        cell: (b) => (
          <ResourceLabel type="bucket">
            <Link
              href={`#s3/buckets/${encodeURIComponent(b.Name)}`}
              onFollow={(e) => {
                e.preventDefault();
                navigate("s3", "buckets", b.Name);
              }}
            >
              {b.Name}
            </Link>
          </ResourceLabel>
        ),
      },
      {
        id: "region",
        header: "AWS Region",
        sortValue: () => activeRegion || regions[0] || "us-east-1",
        cell: () => activeRegion || regions[0] || "us-east-1",
      },
      {
        id: "access",
        header: "Access",
        sortValue: () => "Bucket and objects not public",
        cell: () => "Bucket and objects not public",
      },
      {
        id: "created",
        header: "Creation date",
        sortValue: (b) => b.CreationDate || "",
        cell: (b) => b.CreationDate || "—",
      },
    ],
    [activeRegion, regions, navigate],
  );

  const bucketsCol = useAwsCollection<S3BucketRow>({
    items: buckets,
    columnDefinitions: bucketColumns,
    trackBy: (b) => b.Name,
    storageKey: "s3.buckets",
    selectionType: "single",
    filterMode: "text",
    filteringPlaceholder: "Find buckets by name",
    freeTextFilter: (b) => b.Name,
    initialPageSize: 10,
    stickyHeader: false,
    emptyTitle: "No buckets",
    emptySubtitle: "Create a general purpose bucket to store objects.",
    emptyAction: (
      <Button
        variant="primary"
        onClick={() => {
          setBucketName("");
          setCreateRegion(activeRegion || regions[0] || "us-east-1");
          setCreatePab({ blockAcls: true, ignoreAcls: true, blockPol: true, restrictPub: true });
          setCreateVersioning("disabled");
          setCreateEncryption("AES256");
          setCreateTags([]);
          setCreateBucketMode(true);
        }}
      >
        Create bucket
      </Button>
    ),
    loading: bucketsQ.isLoading,
    tableLabel: "General purpose buckets",
  });
  const selectedBucket = bucketsCol.selectedItems[0]?.Name ?? null;

  const objectsQ = useQuery({
    queryKey: ["s3-objects", activeBucket],
    queryFn: () =>
      apiGet<{ objects: S3ObjectItem[] }>(`/api/console/s3/buckets/${encodeURIComponent(activeBucket!)}/objects`),
    enabled: Boolean(activeBucket),
  });
  const versionsQ = useQuery({
    queryKey: ["s3-versions", activeBucket],
    queryFn: () =>
      apiGet<{ versions: S3VersionItem[] }>(`/api/console/s3/buckets/${encodeURIComponent(activeBucket!)}/versions`),
    enabled: Boolean(activeBucket) && showVersions,
  });
  const policyQ = useQuery({
    queryKey: ["s3-policy", activeBucket],
    queryFn: () =>
      apiGet<{ policy: string | null }>(`/api/console/s3/buckets/${encodeURIComponent(activeBucket!)}/policy`),
    enabled: Boolean(activeBucket),
  });
  const configQ = useQuery({
    queryKey: ["s3-config", activeBucket],
    queryFn: () => apiGet<S3ConfigResp>(`/api/console/s3/buckets/${encodeURIComponent(activeBucket!)}/config`),
    enabled: Boolean(activeBucket),
  });

  const visibleObjectRows = useMemo<S3ObjectItem[]>(() => {
    const allObjects = objectsQ.data?.objects ?? [];
    const folderSet = new Set<string>();
    const directObjects: S3ObjectItem[] = [];
    for (const o of allObjects) {
      if (prefix && !o.Key.startsWith(prefix)) continue;
      const rest = o.Key.slice(prefix.length);
      if (!rest) continue;
      const slash = rest.indexOf("/");
      if (slash >= 0) {
        folderSet.add(prefix + rest.slice(0, slash + 1));
      } else {
        directObjects.push(o);
      }
    }
    const folderRows: S3ObjectItem[] = Array.from(folderSet)
      .sort()
      .map((k) => ({ Key: k, Size: "—", LastModified: "Folder" }));
    return [...folderRows, ...directObjects];
  }, [objectsQ.data?.objects, prefix]);

  const objectColumns = useMemo<AwsColumnDef<S3ObjectItem>[]>(
    () => [
      {
        id: "name",
        header: "Name",
        alwaysVisible: true,
        sortValue: (o) => o.Key.slice(prefix.length),
        cell: (o) =>
          o.Key.endsWith("/") ? (
            <Link
              onFollow={() => {
                setPrefix(o.Key);
              }}
            >
              <span className="aws-mono">{o.Key.slice(prefix.length)}</span>
            </Link>
          ) : (
            <Link
              onFollow={() => {
                objectsColRef.current?.([o]);
              }}
            >
              <ResourceLabel type="object" name={<span className="aws-mono">{o.Key.slice(prefix.length)}</span>} />
            </Link>
          ),
      },
      {
        id: "type",
        header: "Type",
        sortValue: (o) => getObjectTypeLabel(o.Key),
        cell: (o) => getObjectTypeLabel(o.Key),
      },
      {
        id: "lastModified",
        header: "Last modified",
        sortValue: (o) => o.LastModified || "",
        cell: (o) => o.LastModified || "—",
      },
      {
        id: "size",
        header: "Size",
        sortValue: (o) => (o.Key.endsWith("/") ? -1 : Number(o.Size || 0)),
        cell: (o) => (o.Key.endsWith("/") ? "—" : o.Size || "0"),
      },
      {
        id: "storageClass",
        header: "Storage class",
        sortValue: () => "Standard",
        cell: (o) => (o.Key.endsWith("/") ? "—" : "Standard"),
      },
      {
        id: "etag",
        header: "ETag",
        defaultVisible: false,
        sortValue: (o) => o.ETag || "",
        cell: (o) => <span className="aws-mono">{o.ETag || "—"}</span>,
      },
    ],
    [prefix],
  );

  const objectsColRef = useMemo<{ current: ((items: readonly S3ObjectItem[]) => void) | null }>(
    () => ({ current: null }),
    [],
  );

  const objectsCol = useAwsCollection<S3ObjectItem>({
    items: visibleObjectRows,
    columnDefinitions: objectColumns,
    trackBy: (o) => o.Key,
    storageKey: "s3.objects",
    selectionType: "multi",
    filterMode: "text",
    filteringPlaceholder: "Find objects by prefix",
    freeTextFilter: (o) => o.Key,
    resetKey: `${activeBucket || ""}:${prefix}`,
    stickyHeader: false,
    emptyTitle: "No objects",
    emptySubtitle: "No objects at this prefix.",
    emptyAction: (
      <Button
        variant="primary"
        onClick={() => {
          setObjKey(prefix);
          setObjText("");
          setObjFileB64(null);
          setUploadOpen(true);
        }}
      >
        Upload
      </Button>
    ),
    loading: objectsQ.isLoading,
    tableLabel: "Objects",
  });
  objectsColRef.current = objectsCol.setSelectedItems;

  const selectedObjects = objectsCol.selectedItems;
  const selectedObject =
    selectedObjects.length === 1 && !selectedObjects[0].Key.endsWith("/")
      ? selectedObjects[0].Key
      : null;

  const metaQ = useQuery({
    queryKey: ["s3-obj-meta", activeBucket, selectedObject],
    queryFn: () =>
      apiGet<S3ObjectMetaResp>(
        `/api/console/s3/buckets/${encodeURIComponent(activeBucket!)}/object/meta?key=${encodeURIComponent(selectedObject!)}`,
      ),
    enabled: Boolean(activeBucket) && Boolean(selectedObject) && !selectedObject?.endsWith("/"),
  });

  useEffect(() => {
    setPrefix("");
    setShowVersions(false);
    setCorsDraft(DEFAULT_CORS_XML);
    setSseAlgo("AES256");
    setPab({ blockAcls: false, ignoreAcls: false, blockPol: false, restrictPub: false });
    setBTagKey("");
    setBTagVal("");
    setOTagKey("");
    setOTagVal("");
    setPresignModal(null);
    objectsCol.setFilteringText("");
    objectsCol.setSelectedItems([]);
    if (activeBucket) setCreateBucketMode(false);
    clearSplitPanel();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeBucket, clearSplitPanel]);

  useEffect(() => {
    if (policyQ.data?.policy) {
      setPolicyDraft(prettyJson(policyQ.data.policy));
    } else if (activeBucket) {
      setPolicyDraft("");
    }
  }, [policyQ.data, activeBucket]);

  useEffect(() => {
    const cfg = configQ.data;
    if (!cfg) return;
    setCorsDraft(cfg.cors_xml || DEFAULT_CORS_XML);
    setSseAlgo(extractXmlFirst(cfg.encryption_xml || "", "SSEAlgorithm") || "AES256");
    const pxml = cfg.public_access_block_xml || "";
    setPab({
      blockAcls: extractXmlFirst(pxml, "BlockPublicAcls") === "true",
      ignoreAcls: extractXmlFirst(pxml, "IgnorePublicAcls") === "true",
      blockPol: extractXmlFirst(pxml, "BlockPublicPolicy") === "true",
      restrictPub: extractXmlFirst(pxml, "RestrictPublicBuckets") === "true",
    });
  }, [configQ.data]);

  const runS3 = async (label: string, fn: () => Promise<void>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      qc.invalidateQueries({ queryKey: ["s3-buckets"] });
      if (activeBucket) {
        qc.invalidateQueries({ queryKey: ["s3-objects", activeBucket] });
        qc.invalidateQueries({ queryKey: ["s3-versions", activeBucket] });
        qc.invalidateQueries({ queryKey: ["s3-config", activeBucket] });
        qc.invalidateQueries({ queryKey: ["s3-policy", activeBucket] });
      }
      if (activeBucket && selectedObject) {
        qc.invalidateQueries({ queryKey: ["s3-obj-meta", activeBucket, selectedObject] });
      }
      qc.invalidateQueries({ queryKey: ["home-counts"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (!activeBucket || !selectedObject || selectedObject.endsWith("/")) {
      clearSplitPanel();
      return;
    }
    const meta = metaQ.data;
    setSplitPanel({
      header: `Object: ${selectedObject}`,
      content: (
        <Tabs
          tabs={[
            {
              id: "props",
              label: "Properties",
              content: (
                <SpaceBetween size="m">
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button
                      variant="primary"
                      onClick={async () => {
                        try {
                          const res = await apiPost<{ url: string; expires_at: string }>(
                            `/api/console/s3/buckets/${encodeURIComponent(activeBucket)}/presign`,
                            { key: selectedObject, expires_in: Number(presignSecs || 3600) },
                          );
                          setPresignModal({ key: selectedObject, url: res.url, expiresAt: res.expires_at });
                        } catch (e) {
                          notifyError("Presign failed", e instanceof Error ? e.message : String(e));
                        }
                      }}
                    >
                      Share with a presigned URL
                    </Button>
                    <Button
                      onClick={() =>
                        window.open(
                          `/api/console/s3/buckets/${encodeURIComponent(activeBucket)}/object?key=${encodeURIComponent(selectedObject)}&download=1`,
                          "_blank",
                        )
                      }
                    >
                      Download
                    </Button>
                  </SpaceBetween>
                  <KeyValuePairs
                    columns={3}
                    items={[
                      { label: "S3 URI", value: <AwsCopyableValue value={`s3://${activeBucket}/${selectedObject}`} copyLabel="S3 URI" /> },
                      { label: "Object ARN", value: <AwsCopyableValue value={`arn:aws:s3:::${activeBucket}/${selectedObject}`} copyLabel="Object ARN" /> },
                      { label: "Content-Type", value: meta?.headers?.["Content-Type"] || "—" },
                      { label: "Size (bytes)", value: meta?.headers?.["Content-Length"] || "—" },
                      { label: "ETag", value: <span className="aws-mono">{meta?.headers?.ETag || "—"}</span> },
                      { label: "Encryption", value: meta?.headers?.["X-Amz-Server-Side-Encryption"] || "Default" },
                      { label: "Version ID", value: <span className="aws-mono">{meta?.headers?.["X-Amz-Version-Id"] || "null"}</span> },
                      { label: "Last Modified", value: meta?.headers?.["Last-Modified"] || "—" },
                    ]}
                  />
                </SpaceBetween>
              ),
            },
            {
              id: "tags",
              label: `Tags (${meta?.tags?.length || 0})`,
              content: (
                <SpaceBetween size="s">
                  <SpaceBetween direction="horizontal" size="xs">
                    <Input value={oTagKey} onChange={({ detail }) => setOTagKey(detail.value)} placeholder="Key" />
                    <Input value={oTagVal} onChange={({ detail }) => setOTagVal(detail.value)} placeholder="Value" />
                    <Button
                      loading={busy}
                      disabled={!oTagKey.trim()}
                      onClick={() =>
                        runS3("Updated object tags", async () => {
                          const merged = [...(meta?.tags || []).filter((t) => t.Key !== oTagKey.trim()), { Key: oTagKey.trim(), Value: oTagVal }];
                          const body = `<Tagging><TagSet>${merged.map((t) => `<Tag><Key>${escXml(t.Key)}</Key><Value>${escXml(t.Value)}</Value></Tag>`).join("")}</TagSet></Tagging>`;
                          await awsRest("s3", "PutObjectTagging", "PUT", `/${encodeURIComponent(activeBucket)}/${escapeS3KeyPath(selectedObject)}?tagging`, {
                            body,
                            headers: { "Content-Type": "application/xml" },
                          });
                          setOTagKey("");
                          setOTagVal("");
                        })
                      }
                    >
                      Add tag
                    </Button>
                  </SpaceBetween>
                  <Table
                    variant="embedded"
                    items={meta?.tags || []}
                    columnDefinitions={[
                      { id: "k", header: "Key", cell: (t) => <span className="aws-mono">{t.Key}</span> },
                      { id: "v", header: "Value", cell: (t) => t.Value },
                      {
                        id: "d",
                        header: "Action",
                        cell: (t) => (
                          <Button
                            variant="inline-link"
                            onClick={() =>
                              runS3("Deleted object tag", async () => {
                                const kept = (meta?.tags || []).filter((x) => x.Key !== t.Key);
                                if (kept.length === 0) {
                                  await awsRest("s3", "DeleteObjectTagging", "DELETE", `/${encodeURIComponent(activeBucket)}/${escapeS3KeyPath(selectedObject)}?tagging`);
                                } else {
                                  const body = `<Tagging><TagSet>${kept.map((x) => `<Tag><Key>${escXml(x.Key)}</Key><Value>${escXml(x.Value)}</Value></Tag>`).join("")}</TagSet></Tagging>`;
                                  await awsRest("s3", "PutObjectTagging", "PUT", `/${encodeURIComponent(activeBucket)}/${escapeS3KeyPath(selectedObject)}?tagging`, { body, headers: { "Content-Type": "application/xml" } });
                                }
                              })
                            }
                          >
                            Delete
                          </Button>
                        ),
                      },
                    ]}
                    empty={<Box>No object tags.</Box>}
                  />
                </SpaceBetween>
              ),
            },
          ]}
        />
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeBucket, selectedObject, metaQ.data, oTagKey, oTagVal, presignSecs, busy]);

  const copyText = (text: string, label: string) => {
    try {
      navigator.clipboard?.writeText(text);
    } catch {
      // ignore clipboard errors in non-secure contexts
    }
    notifySuccess(`Copied ${label}`);
  };

  if (route.view === "table-buckets") {
    return <S3TablesView />;
  }
  if (route.view === "vector-buckets") {
    return <S3VectorsView />;
  }
  if (activeBucket) {
    const allObjects = objectsQ.data?.objects ?? [];
    const versioningEnabled = extractXmlFirst(configQ.data?.versioning_xml || "", "Status") === "Enabled";
    const bucketTags = parseTagXML(configQ.data?.tagging_xml);
    const lifecycleRules = parseLifecycleXML(configQ.data?.lifecycle_xml);

    const crumbs = [
      { text: activeBucket, href: `#s3/buckets/${encodeURIComponent(activeBucket)}` },
      ...prefix
        .split("/")
        .filter(Boolean)
        .map((seg, i, arr) => ({ text: seg, href: `#prefix:${arr.slice(0, i + 1).join("/")}/` })),
    ];

    const nonFolderSelectedKeys = selectedObjects
      .map((o) => o.Key)
      .filter((k) => !k.endsWith("/"));

    const openPresignFor = async (key: string) => {
      try {
        const res = await apiPost<{ url: string; expires_at: string }>(
          `/api/console/s3/buckets/${encodeURIComponent(activeBucket)}/presign`,
          { key, expires_in: Number(presignSecs || 3600) },
        );
        setPresignModal({ key, url: res.url, expiresAt: res.expires_at });
      } catch (e) {
        notifyError("Presign failed", e instanceof Error ? e.message : String(e));
      }
    };

    return (
      <SpaceBetween size="l">
        <Header
          variant="h1"
          info={<AwsInfoLink service="s3" view="buckets" />}
          actions={
            <SpaceBetween direction="horizontal" size="xs">
              <Button onClick={() => navigate("s3", "buckets")}>Back to buckets</Button>
              <Button iconName="refresh" ariaLabel="Refresh bucket" onClick={() => { objectsQ.refetch(); policyQ.refetch(); configQ.refetch(); }} />
            </SpaceBetween>
          }
        >
          <span className="aws-page-title-wrap"><ServiceIcon id="s3" size="md" /><span>{activeBucket}</span></span>
        </Header>

        <Tabs
          onChange={({ detail }) => {
            if (detail.activeTabId !== "objects") {
              objectsCol.setSelectedItems([]);
              clearSplitPanel();
            }
          }}
          tabs={[
            {
              id: "objects",
              label: `Objects (${allObjects.length})`,
              content: (
                <SpaceBetween size="s">
                  <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", gap: 12, flexWrap: "wrap" }}>
                    <BreadcrumbGroup
                      items={crumbs}
                      onFollow={(e) => {
                        e.preventDefault();
                        const href = e.detail.href || "";
                        if (href.startsWith("#prefix:")) setPrefix(href.slice(8));
                        else setPrefix("");
                        objectsCol.setSelectedItems([]);
                      }}
                    />
                    <Toggle
                      checked={showVersions}
                      onChange={({ detail }) => {
                        setShowVersions(detail.checked);
                        if (detail.checked) {
                          objectsCol.setSelectedItems([]);
                          clearSplitPanel();
                        }
                      }}
                    >
                      Show versions
                    </Toggle>
                  </div>

                  {showVersions ? (
                    <Table
                      loading={versionsQ.isLoading}
                      items={versionsQ.data?.versions ?? []}
                      columnDefinitions={[
                        { id: "key", header: "Key", cell: (v) => <span className="aws-mono">{v.Key}</span> },
                        { id: "vid", header: "Version ID", cell: (v) => <span className="aws-mono">{v.VersionId}</span> },
                        { id: "latest", header: "Latest", cell: (v) => v.IsLatest === "true" ? <StatusIndicator type="success">Yes</StatusIndicator> : "No" },
                        { id: "sz", header: "Size", cell: (v) => v.Size || "0" },
                        { id: "mod", header: "Last modified", cell: (v) => v.LastModified || "—" },
                      ]}
                      empty={<Box textAlign="center">No object versions found (enable versioning in Properties).</Box>}
                    />
                  ) : (
                    <Table
                      {...objectsCol.tableProps}
                      variant="container"
                      stickyHeader={false}
                      header={
                        <Header
                          variant="h2"
                          counter={objectsCol.headerCounter}
                          info={<AwsInfoLink service="s3" view="objects" />}
                          actions={
                            <SpaceBetween direction="horizontal" size="xs">
                              <Button iconName="refresh" ariaLabel="Refresh objects" onClick={() => objectsQ.refetch()} />
                              <Button
                                disabled={selectedObjects.length !== 1}
                                onClick={() => {
                                  const key = selectedObjects[0]?.Key;
                                  if (key) copyText(`s3://${activeBucket}/${key}`, "S3 URI");
                                }}
                              >
                                Copy S3 URI
                              </Button>
                              <Button
                                disabled={!selectedObject}
                                onClick={() =>
                                  selectedObject &&
                                  window.open(
                                    `/api/console/s3/buckets/${encodeURIComponent(activeBucket)}/object?key=${encodeURIComponent(selectedObject)}&download=1`,
                                    "_blank",
                                  )
                                }
                              >
                                Download
                              </Button>
                              <ButtonDropdown
                                disabled={selectedObjects.length === 0}
                                onItemClick={({ detail }) => {
                                  if (detail.id === "presign" && selectedObject) {
                                    void openPresignFor(selectedObject);
                                  } else if (detail.id === "copy-uri" && selectedObjects[0]) {
                                    copyText(`s3://${activeBucket}/${selectedObjects[0].Key}`, "S3 URI");
                                  } else if (detail.id === "copy-arn" && selectedObjects[0]) {
                                    copyText(`arn:aws:s3:::${activeBucket}/${selectedObjects[0].Key}`, "Object ARN");
                                  } else if (detail.id === "delete" && nonFolderSelectedKeys.length > 0) {
                                    setDeleteObjectsModal(nonFolderSelectedKeys);
                                  }
                                }}
                                items={[
                                  { id: "presign", text: "Share with a presigned URL", disabled: !selectedObject },
                                  { id: "copy-uri", text: "Copy S3 URI", disabled: selectedObjects.length !== 1 },
                                  { id: "copy-arn", text: "Copy ARN", disabled: selectedObjects.length !== 1 },
                                  { id: "delete", text: "Delete", disabled: nonFolderSelectedKeys.length === 0 },
                                ]}
                              >
                                Actions
                              </ButtonDropdown>
                              <Button
                                disabled={nonFolderSelectedKeys.length === 0}
                                onClick={() => setDeleteObjectsModal(nonFolderSelectedKeys)}
                              >
                                Delete
                              </Button>
                              <Button onClick={() => { setFolderName(""); setFolderOpen(true); }}>Create folder</Button>
                              <Button variant="primary" onClick={() => { setObjKey(prefix); setObjText(""); setObjFileB64(null); setUploadOpen(true); }}>
                                Upload
                              </Button>
                            </SpaceBetween>
                          }
                        >
                          Objects
                        </Header>
                      }
                    />
                  )}
                </SpaceBetween>
              ),
            },
            {
              id: "properties",
              label: "Properties",
              content: (
                <SpaceBetween size="l">
                  <Container header={<Header variant="h2">Bucket overview</Header>}>
                    <KeyValuePairs
                      columns={3}
                      items={[
                        { label: "Bucket name", value: activeBucket },
                        { label: "AWS Region", value: activeRegion || regions[0] || "us-east-1" },
                        { label: "ARN", value: <AwsCopyableValue value={`arn:aws:s3:::${activeBucket}`} copyLabel="Bucket ARN" /> },
                      ]}
                    />
                  </Container>
                  <Container header={<Header variant="h2">Bucket Versioning</Header>}>
                    <Toggle
                      checked={versioningEnabled}
                      disabled={busy}
                      onChange={({ detail }) =>
                        runS3(detail.checked ? "Enabled bucket versioning" : "Suspended bucket versioning", async () => {
                          const body = `<VersioningConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Status>${detail.checked ? "Enabled" : "Suspended"}</Status></VersioningConfiguration>`;
                          await awsRest("s3", "PutBucketVersioning", "PUT", `/${encodeURIComponent(activeBucket)}?versioning`, {
                            body,
                            headers: { "Content-Type": "application/xml" },
                          });
                        })
                      }
                    >
                      Enable versioning (preserves every object version)
                    </Toggle>
                  </Container>
                  <Container
                    header={
                      <Header
                        variant="h2"
                        actions={
                          <Button
                            variant="primary"
                            loading={busy}
                            onClick={() =>
                              runS3(`Configured ${sseAlgo} encryption`, async () => {
                                const body = `<ServerSideEncryptionConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Rule><ApplyServerSideEncryptionByDefault><SSEAlgorithm>${sseAlgo}</SSEAlgorithm></ApplyServerSideEncryptionByDefault></Rule></ServerSideEncryptionConfiguration>`;
                                await awsRest("s3", "PutBucketEncryption", "PUT", `/${encodeURIComponent(activeBucket)}?encryption`, {
                                  body,
                                  headers: { "Content-Type": "application/xml" },
                                });
                              })
                            }
                          >
                            Save encryption
                          </Button>
                        }
                      >
                        Default encryption
                      </Header>
                    }
                  >
                    <Select
                      selectedOption={{ value: sseAlgo, label: sseAlgo === "aws:kms" ? "SSE-KMS (aws:kms)" : "SSE-S3 (AES256)" }}
                      onChange={({ detail }) => setSseAlgo(detail.selectedOption.value || "AES256")}
                      options={[
                        { value: "AES256", label: "SSE-S3 (AES256)" },
                        { value: "aws:kms", label: "SSE-KMS (aws:kms)" },
                      ]}
                    />
                  </Container>
                  <Container header={<Header variant="h2">Tags ({bucketTags.length})</Header>}>
                    <SpaceBetween size="s">
                      <SpaceBetween direction="horizontal" size="xs">
                        <Input value={bTagKey} onChange={({ detail }) => setBTagKey(detail.value)} placeholder="Key" />
                        <Input value={bTagVal} onChange={({ detail }) => setBTagVal(detail.value)} placeholder="Value" />
                        <Button
                          loading={busy}
                          disabled={!bTagKey.trim() || Boolean(configQ.data?.errors?.tagging)}
                          onClick={() =>
                            runS3("Saved bucket tag", async () => {
                              const merged = [...bucketTags.filter((t) => t.Key !== bTagKey.trim()), { Key: bTagKey.trim(), Value: bTagVal }];
                              const body = `<Tagging><TagSet>${merged.map((t) => `<Tag><Key>${escXml(t.Key)}</Key><Value>${escXml(t.Value)}</Value></Tag>`).join("")}</TagSet></Tagging>`;
                              await awsRest("s3", "PutBucketTagging", "PUT", `/${encodeURIComponent(activeBucket)}?tagging`, {
                                body,
                                headers: { "Content-Type": "application/xml" },
                              });
                              setBTagKey("");
                              setBTagVal("");
                            })
                          }
                        >
                          Add tag
                        </Button>
                      </SpaceBetween>
                      <Table
                        variant="embedded"
                        items={bucketTags}
                        columnDefinitions={[
                          { id: "k", header: "Key", cell: (t) => <span className="aws-mono">{t.Key}</span> },
                          { id: "v", header: "Value", cell: (t) => t.Value },
                          {
                            id: "d",
                            header: "Action",
                            cell: (t) => (
                              <Button
                                variant="inline-link"
                                onClick={() =>
                                  runS3("Deleted bucket tag", async () => {
                                    const kept = bucketTags.filter((x) => x.Key !== t.Key);
                                    if (kept.length === 0) {
                                      await awsRest("s3", "DeleteBucketTagging", "DELETE", `/${encodeURIComponent(activeBucket)}?tagging`);
                                    } else {
                                      const body = `<Tagging><TagSet>${kept.map((x) => `<Tag><Key>${escXml(x.Key)}</Key><Value>${escXml(x.Value)}</Value></Tag>`).join("")}</TagSet></Tagging>`;
                                      await awsRest("s3", "PutBucketTagging", "PUT", `/${encodeURIComponent(activeBucket)}?tagging`, { body, headers: { "Content-Type": "application/xml" } });
                                    }
                                  })
                                }
                              >
                                Delete
                              </Button>
                            ),
                          },
                        ]}
                        empty={<Box>No tags.</Box>}
                      />
                    </SpaceBetween>
                  </Container>
                  <Container header={<Header variant="h2">Event notifications</Header>}>
                    <SpaceBetween size="s">
                      <ColumnLayout columns={3}>
                        <FormField label="Destination ARN (Lambda / SQS / SNS)">
                          <Input value={notifArn} onChange={({ detail }) => setNotifArn(detail.value)} placeholder="arn:aws:sqs:us-east-1:111111111111:events" />
                        </FormField>
                        <FormField label="Event type">
                          <Select
                            selectedOption={{ label: notifEvent, value: notifEvent }}
                            onChange={({ detail }) => setNotifEvent(detail.selectedOption.value || "s3:ObjectCreated:*")}
                            options={[
                              { label: "s3:ObjectCreated:*", value: "s3:ObjectCreated:*" },
                              { label: "s3:ObjectCreated:Put", value: "s3:ObjectCreated:Put" },
                              { label: "s3:ObjectRemoved:*", value: "s3:ObjectRemoved:*" },
                            ]}
                          />
                        </FormField>
                        <FormField label="Prefix filter (optional)">
                          <Input value={notifPrefix} onChange={({ detail }) => setNotifPrefix(detail.value)} placeholder="uploads/" />
                        </FormField>
                      </ColumnLayout>
                      <Button
                        disabled={!notifArn.trim()}
                        loading={busy}
                        onClick={() =>
                          runS3("Saved bucket event notification", async () => {
                            const arn = notifArn.trim();
                            const filterXml = notifPrefix.trim()
                              ? `<Filter><S3Key><FilterRule><Name>prefix</Name><Value>${escXml(notifPrefix.trim())}</Value></FilterRule></S3Key></Filter>`
                              : "";
                            let inner = "";
                            if (arn.includes(":lambda:")) {
                              inner = `<CloudFunctionConfiguration><Id>arena-notif</Id><CloudFunction>${escXml(arn)}</CloudFunction><Event>${escXml(notifEvent)}</Event>${filterXml}</CloudFunctionConfiguration>`;
                            } else if (arn.includes(":sns:")) {
                              inner = `<TopicConfiguration><Id>arena-notif</Id><Topic>${escXml(arn)}</Topic><Event>${escXml(notifEvent)}</Event>${filterXml}</TopicConfiguration>`;
                            } else {
                              inner = `<QueueConfiguration><Id>arena-notif</Id><Queue>${escXml(arn)}</Queue><Event>${escXml(notifEvent)}</Event>${filterXml}</QueueConfiguration>`;
                            }
                            const body = `<NotificationConfiguration>${inner}</NotificationConfiguration>`;
                            await awsRest("s3", "PutBucketNotificationConfiguration", "PUT", `/${encodeURIComponent(activeBucket)}?notification`, {
                              body,
                              headers: { "Content-Type": "application/xml" },
                            });
                          })
                        }
                      >
                        Save notification
                      </Button>
                    </SpaceBetween>
                  </Container>
                </SpaceBetween>
              ),
            },
            {
              id: "permissions",
              label: "Permissions",
              content: (
                <SpaceBetween size="l">
                  <Container
                    header={
                      <Header
                        variant="h2"
                        actions={
                          <Button
                            variant="primary"
                            loading={busy}
                            onClick={() =>
                              runS3("Updated Block Public Access", async () => {
                                const body = `<PublicAccessBlockConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><BlockPublicAcls>${pab.blockAcls}</BlockPublicAcls><IgnorePublicAcls>${pab.ignoreAcls}</IgnorePublicAcls><BlockPublicPolicy>${pab.blockPol}</BlockPublicPolicy><RestrictPublicBuckets>${pab.restrictPub}</RestrictPublicBuckets></PublicAccessBlockConfiguration>`;
                                await awsRest("s3", "PutPublicAccessBlock", "PUT", `/${encodeURIComponent(activeBucket)}?publicAccessBlock`, {
                                  body,
                                  headers: { "Content-Type": "application/xml" },
                                });
                              })
                            }
                          >
                            Save public access block
                          </Button>
                        }
                      >
                        Block public access (bucket settings)
                      </Header>
                    }
                  >
                    <SpaceBetween size="xs">
                      <Checkbox checked={pab.blockAcls} onChange={({ detail }) => setPab((p) => ({ ...p, blockAcls: detail.checked }))}>Block public ACLs</Checkbox>
                      <Checkbox checked={pab.ignoreAcls} onChange={({ detail }) => setPab((p) => ({ ...p, ignoreAcls: detail.checked }))}>Ignore public ACLs</Checkbox>
                      <Checkbox checked={pab.blockPol} onChange={({ detail }) => setPab((p) => ({ ...p, blockPol: detail.checked }))}>Block public bucket policies</Checkbox>
                      <Checkbox checked={pab.restrictPub} onChange={({ detail }) => setPab((p) => ({ ...p, restrictPub: detail.checked }))}>Restrict public buckets</Checkbox>
                    </SpaceBetween>
                  </Container>
                  <Container
                    header={
                      <Header
                        variant="h2"
                        actions={
                          <SpaceBetween direction="horizontal" size="xs">
                            <Button onClick={() => setPolicyDraft(DEFAULT_BUCKET_POLICY.replace("BUCKET_NAME", activeBucket))}>Insert template</Button>
                            <Button disabled={!policyQ.data?.policy} onClick={() => runS3("Deleted bucket policy", async () => { await awsRest("s3", "DeleteBucketPolicy", "DELETE", `/${encodeURIComponent(activeBucket)}?policy`); setPolicyDraft(""); })}>Delete policy</Button>
                            <Button variant="primary" loading={busy} onClick={() => runS3("Saved bucket policy", async () => { JSON.parse(policyDraft); await awsRest("s3", "PutBucketPolicy", "PUT", `/${encodeURIComponent(activeBucket)}?policy`, { body: policyDraft, headers: { "Content-Type": "application/json" } }); })}>Save changes</Button>
                          </SpaceBetween>
                        }
                      >
                        Bucket policy
                      </Header>
                    }
                  >
                    <Textarea rows={10} className="aws-code-editor" value={policyDraft} onChange={({ detail }) => setPolicyDraft(detail.value)} placeholder="No bucket policy attached." />
                  </Container>
                  <Container
                    header={
                      <Header
                        variant="h2"
                        actions={
                          <SpaceBetween direction="horizontal" size="xs">
                            <Button onClick={() => runS3("Deleted CORS config", async () => { await awsRest("s3", "DeleteBucketCors", "DELETE", `/${encodeURIComponent(activeBucket)}?cors`); })}>Delete CORS</Button>
                            <Button variant="primary" loading={busy} onClick={() => runS3("Saved CORS config", async () => { await awsRest("s3", "PutBucketCors", "PUT", `/${encodeURIComponent(activeBucket)}?cors`, { body: corsDraft, headers: { "Content-Type": "application/xml" } }); })}>Save CORS</Button>
                          </SpaceBetween>
                        }
                      >
                        Cross-origin resource sharing (CORS)
                      </Header>
                    }
                  >
                    <Textarea rows={7} className="aws-code-editor" value={corsDraft} onChange={({ detail }) => setCorsDraft(detail.value)} />
                  </Container>
                </SpaceBetween>
              ),
            },
            {
              id: "management",
              label: "Management",
              content: (
                <Container
                  header={
                    <Header
                      variant="h2"
                      actions={
                        <Button disabled={lifecycleRules.length === 0} onClick={() => runS3("Deleted lifecycle rules", async () => { await awsRest("s3", "DeleteBucketLifecycle", "DELETE", `/${encodeURIComponent(activeBucket)}?lifecycle`); })}>
                          Delete all rules
                        </Button>
                      }
                    >
                      Lifecycle rules ({lifecycleRules.length})
                    </Header>
                  }
                >
                  <SpaceBetween size="m">
                    <SpaceBetween direction="horizontal" size="xs">
                      <Input value={lcId} onChange={({ detail }) => setLcId(detail.value)} placeholder="Rule ID" />
                      <Input value={lcPrefix} onChange={({ detail }) => setLcPrefix(detail.value)} placeholder="Prefix (e.g. logs/)" />
                      <Input type="number" value={lcDays} onChange={({ detail }) => setLcDays(detail.value)} placeholder="Days" />
                      <Button
                        variant="primary"
                        loading={busy}
                        disabled={Boolean(configQ.data?.errors?.lifecycle)}
                        onClick={() =>
                          runS3("Saved lifecycle rule", async () => {
                            const rules = [
                              ...lifecycleRules.filter((r) => r.id !== lcId.trim()),
                              { id: lcId.trim() || "rule-1", prefix: lcPrefix.trim(), days: lcDays || "30", status: "Enabled" },
                            ];
                            const body = `<LifecycleConfiguration>${rules.map((r) => `<Rule><ID>${escXml(r.id)}</ID><Filter><Prefix>${escXml(r.prefix)}</Prefix></Filter><Status>${escXml(r.status)}</Status><Expiration><Days>${escXml(r.days)}</Days></Expiration></Rule>`).join("")}</LifecycleConfiguration>`;
                            await awsRest("s3", "PutBucketLifecycleConfiguration", "PUT", `/${encodeURIComponent(activeBucket)}?lifecycle`, {
                              body,
                              headers: { "Content-Type": "application/xml" },
                            });
                          })
                        }
                      >
                        Add expiration rule
                      </Button>
                    </SpaceBetween>
                    <Table
                      variant="embedded"
                      items={lifecycleRules}
                      columnDefinitions={[
                        { id: "id", header: "Rule ID", cell: (r) => <span className="aws-mono">{r.id}</span> },
                        { id: "pfx", header: "Prefix", cell: (r) => r.prefix || "(all objects)" },
                        { id: "days", header: "Expire after (days)", cell: (r) => r.days },
                        { id: "st", header: "Status", cell: (r) => <StatusIndicator type="success">{r.status}</StatusIndicator> },
                      ]}
                      empty={<Box>No lifecycle rules configured.</Box>}
                    />
                  </SpaceBetween>
                </Container>
              ),
            },
          ]}
        />

        {/* Upload Modal */}
        <Modal
          visible={uploadOpen}
          onDismiss={() => setUploadOpen(false)}
          header={`Upload object to ${activeBucket}`}
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => setUploadOpen(false)}>Cancel</Button>
                <Button
                  variant="primary"
                  loading={busy}
                  disabled={!objKey.trim() || objKey.trim().endsWith("/")}
                  onClick={() =>
                    runS3(`Uploaded ${objKey.trim()}`, async () => {
                      const path = `/${encodeURIComponent(activeBucket)}/${escapeS3KeyPath(objKey.trim())}`;
                      await awsRest("s3", "PutObject", "PUT", path, {
                        headers: { "Content-Type": objContentType || "application/octet-stream" },
                        bodyBase64: objFileB64 !== null ? objFileB64 : utf8ToBase64(objText),
                      });
                      setUploadOpen(false);
                    })
                  }
                >
                  Upload
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
          <SpaceBetween size="m">
            <FormField label="Object key (e.g. config/app.json)"><Input value={objKey} onChange={({ detail }) => setObjKey(detail.value)} /></FormField>
            <FormField label="Choose a local file (optional)">
              <input
                type="file"
                onChange={(e) => {
                  const file = e.target.files?.[0];
                  if (!file) return;
                  if (!objKey || objKey.endsWith("/")) setObjKey(`${objKey}${file.name}`);
                  setObjContentType(file.type || "application/octet-stream");
                  const reader = new FileReader();
                  reader.onload = () => {
                    const res = String(reader.result || "");
                    const idx = res.indexOf(",");
                    setObjFileB64(idx >= 0 ? res.slice(idx + 1) : res);
                  };
                  reader.readAsDataURL(file);
                }}
              />
            </FormField>
            {!objFileB64 && (
              <FormField label="Inline text content"><Textarea rows={5} className="aws-code-editor" value={objText} onChange={({ detail }) => setObjText(detail.value)} /></FormField>
            )}
            <FormField label="Content-Type"><Input value={objContentType} onChange={({ detail }) => setObjContentType(detail.value)} /></FormField>
          </SpaceBetween>
        </Modal>

        {/* Create Folder Modal */}
        <Modal
          visible={folderOpen}
          onDismiss={() => setFolderOpen(false)}
          header="Create folder"
          footer={
            <Box float="right">
              <SpaceBetween direction="horizontal" size="xs">
                <Button onClick={() => setFolderOpen(false)}>Cancel</Button>
                <Button
                  variant="primary"
                  loading={busy}
                  disabled={!folderName.trim()}
                  onClick={() =>
                    runS3("Created folder", async () => {
                      const clean = folderName.trim().replace(/^\/+|\/+$/g, "");
                      const key = `${prefix}${clean}/`;
                      await awsRest("s3", "PutObject", "PUT", `/${encodeURIComponent(activeBucket)}/${escapeS3KeyPath(key)}`, {
                        headers: { "Content-Type": "application/x-directory" },
                        bodyBase64: "",
                      });
                      setFolderOpen(false);
                    })
                  }
                >
                  Create folder
                </Button>
              </SpaceBetween>
            </Box>
          }
        >
          <FormField label="Folder name"><Input value={folderName} onChange={({ detail }) => setFolderName(detail.value)} placeholder="logs" /></FormField>
        </Modal>

        {/* Presigned URL Modal */}
        <Modal closeAriaLabel="Close" visible={presignModal !== null} onDismiss={() => setPresignModal(null)} header={`Presigned URL: ${presignModal?.key || ""}`}>
          <SpaceBetween size="s">
            <FormField label="Expires in (seconds, 60–604800)">
              <SpaceBetween direction="horizontal" size="xs">
                <Input type="number" value={presignSecs} onChange={({ detail }) => setPresignSecs(detail.value)} />
                <Button
                  loading={busy}
                  onClick={async () => {
                    if (!presignModal) return;
                    setBusy(true);
                    try {
                      const res = await apiPost<{ url: string; expires_at: string }>(
                        `/api/console/s3/buckets/${encodeURIComponent(activeBucket)}/presign`,
                        { key: presignModal.key, expires_in: Number(presignSecs || 3600) },
                      );
                      setPresignModal({ key: presignModal.key, url: res.url, expiresAt: res.expires_at });
                    } catch (e) {
                      notifyError("Failed to generate presigned URL", e instanceof Error ? e.message : String(e));
                    } finally {
                      setBusy(false);
                    }
                  }}
                >
                  Regenerate
                </Button>
              </SpaceBetween>
            </FormField>
            <Textarea rows={6} readOnly className="aws-code-editor" value={presignModal?.url || ""} />
            <CopyToClipboard textToCopy={presignModal?.url || ""} copyButtonText="Copy presigned URL" copySuccessText="Copied" copyErrorText="Failed" />
            <Box variant="small" color="text-body-secondary">Valid until: {presignModal?.expiresAt}</Box>
          </SpaceBetween>
        </Modal>
        {/* Delete Objects Confirmation Modal */}
        <AwsConfirmDeleteModal
          visible={deleteObjectsModal !== null}
          title={`Delete object${(deleteObjectsModal?.length ?? 0) === 1 ? "" : "s"}`}
          resourceType="object"
          resourceNames={deleteObjectsModal ?? []}
          confirmWord="permanently delete"
          warningMessage="Permanently deleting objects cannot be undone."
          confirmLabel="Delete objects"
          loading={busy}
          onDismiss={() => setDeleteObjectsModal(null)}
          onConfirm={() => {
            const keys = deleteObjectsModal ?? [];
            if (keys.length === 0) return;
            void runS3(`Deleted ${keys.length} object(s)`, async () => {
              for (const k of keys) {
                await awsRest("s3", "DeleteObject", "DELETE", `/${encodeURIComponent(activeBucket)}/${escapeS3KeyPath(k)}`);
              }
              objectsCol.setSelectedItems([]);
              setDeleteObjectsModal(null);
            });
          }}
        />
      </SpaceBetween>
    );
  }

  if (createBucketMode) {
    const trimmedName = bucketName.trim();
    const allPabBlocked =
      createPab.blockAcls && createPab.ignoreAcls && createPab.blockPol && createPab.restrictPub;
    const regionOptions = (regions.length > 0 ? regions : ["us-east-1"]).map((r) => ({
      value: r,
      label: r,
    }));

    const handleCreateBucketSubmit = () => {
      if (!trimmedName) return;
      void runS3(`Created bucket ${trimmedName}`, async () => {
        await awsRest("s3", "CreateBucket", "PUT", `/${encodeURIComponent(trimmedName)}`);
        const pabXml = `<PublicAccessBlockConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><BlockPublicAcls>${createPab.blockAcls}</BlockPublicAcls><IgnorePublicAcls>${createPab.ignoreAcls}</IgnorePublicAcls><BlockPublicPolicy>${createPab.blockPol}</BlockPublicPolicy><RestrictPublicBuckets>${createPab.restrictPub}</RestrictPublicBuckets></PublicAccessBlockConfiguration>`;
        await awsRest("s3", "PutPublicAccessBlock", "PUT", `/${encodeURIComponent(trimmedName)}?publicAccessBlock`, {
          body: pabXml,
          headers: { "Content-Type": "application/xml" },
        });
        if (createVersioning === "enabled") {
          const verXml = `<VersioningConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Status>Enabled</Status></VersioningConfiguration>`;
          await awsRest("s3", "PutBucketVersioning", "PUT", `/${encodeURIComponent(trimmedName)}?versioning`, {
            body: verXml,
            headers: { "Content-Type": "application/xml" },
          });
        }
        const sseXml = `<ServerSideEncryptionConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Rule><ApplyServerSideEncryptionByDefault><SSEAlgorithm>${createEncryption}</SSEAlgorithm></ApplyServerSideEncryptionByDefault></Rule></ServerSideEncryptionConfiguration>`;
        await awsRest("s3", "PutBucketEncryption", "PUT", `/${encodeURIComponent(trimmedName)}?encryption`, {
          body: sseXml,
          headers: { "Content-Type": "application/xml" },
        });
        const validTags = createTags.filter((t) => t.key.trim());
        if (validTags.length > 0) {
          const tagXml = `<Tagging><TagSet>${validTags.map((t) => `<Tag><Key>${escXml(t.key.trim())}</Key><Value>${escXml(t.value)}</Value></Tag>`).join("")}</TagSet></Tagging>`;
          await awsRest("s3", "PutBucketTagging", "PUT", `/${encodeURIComponent(trimmedName)}?tagging`, {
            body: tagXml,
            headers: { "Content-Type": "application/xml" },
          });
        }
        setCreateBucketMode(false);
        setBucketName("");
      });
    };

    return (
      <form
        onSubmit={(e) => {
          e.preventDefault();
          handleCreateBucketSubmit();
        }}
      >
        <Form
          header={
            <Header
              variant="h1"
              info={<AwsInfoLink service="s3" view="buckets" />}
              description="Buckets are containers for data stored in S3."
            >
              Create bucket
            </Header>
          }
          actions={
            <SpaceBetween direction="horizontal" size="xs">
              <Button variant="link" onClick={() => setCreateBucketMode(false)} disabled={busy}>
                Cancel
              </Button>
              <Button variant="primary" loading={busy} disabled={!trimmedName} onClick={handleCreateBucketSubmit}>
                Create bucket
              </Button>
            </SpaceBetween>
          }
        >
          <SpaceBetween size="l">
            <Container header={<Header variant="h2">General configuration</Header>}>
              <SpaceBetween size="m">
                <FormField
                  label="AWS Region"
                  description="Region where the bucket will be created."
                >
                  <Select
                    selectedOption={{ value: createRegion, label: createRegion }}
                    onChange={({ detail }) => setCreateRegion(detail.selectedOption.value || "us-east-1")}
                    options={regionOptions}
                  />
                </FormField>
                <FormField
                  label="Bucket name"
                  constraintText="Bucket name must be unique and must follow DNS naming rules (3–63 lowercase letters, numbers, dots, and hyphens)."
                >
                  <Input
                    value={bucketName}
                    onChange={({ detail }) => setBucketName(detail.value)}
                    placeholder="my-arena-bucket"
                  />
                </FormField>
              </SpaceBetween>
            </Container>

            <Container
              header={
                <Header
                  variant="h2"
                  description="Public access is granted to buckets and objects through ACLs, bucket policies, or both."
                >
                  Block Public Access settings for this bucket
                </Header>
              }
            >
              <SpaceBetween size="s">
                <Checkbox
                  checked={allPabBlocked}
                  onChange={({ detail }) =>
                    setCreatePab({
                      blockAcls: detail.checked,
                      ignoreAcls: detail.checked,
                      blockPol: detail.checked,
                      restrictPub: detail.checked,
                    })
                  }
                >
                  <strong>Block all public access</strong>
                </Checkbox>
                <Box padding={{ left: "l" }}>
                  <SpaceBetween size="xs">
                    <Checkbox
                      checked={createPab.blockAcls}
                      onChange={({ detail }) => setCreatePab((p) => ({ ...p, blockAcls: detail.checked }))}
                    >
                      Block public access to buckets and objects granted through new access control lists (ACLs)
                    </Checkbox>
                    <Checkbox
                      checked={createPab.ignoreAcls}
                      onChange={({ detail }) => setCreatePab((p) => ({ ...p, ignoreAcls: detail.checked }))}
                    >
                      Block public access to buckets and objects granted through any access control lists (ACLs)
                    </Checkbox>
                    <Checkbox
                      checked={createPab.blockPol}
                      onChange={({ detail }) => setCreatePab((p) => ({ ...p, blockPol: detail.checked }))}
                    >
                      Block public access to buckets and objects granted through new public bucket or access point policies
                    </Checkbox>
                    <Checkbox
                      checked={createPab.restrictPub}
                      onChange={({ detail }) => setCreatePab((p) => ({ ...p, restrictPub: detail.checked }))}
                    >
                      Block public and cross-account access to buckets and objects through any public bucket or access point policies
                    </Checkbox>
                  </SpaceBetween>
                </Box>
              </SpaceBetween>
            </Container>

            <Container header={<Header variant="h2">Bucket Versioning</Header>}>
              <RadioGroup
                value={createVersioning}
                onChange={({ detail }) => setCreateVersioning(detail.value as "disabled" | "enabled")}
                items={[
                  { value: "disabled", label: "Disable" },
                  { value: "enabled", label: "Enable", description: "Keep multiple variants of an object in the same bucket." },
                ]}
              />
            </Container>

            <Container header={<Header variant="h2">Tags - optional</Header>}>
              <AwsTagsEditor items={createTags} onChange={setCreateTags} />
            </Container>

            <Container header={<Header variant="h2">Default encryption</Header>}>
              <RadioGroup
                value={createEncryption}
                onChange={({ detail }) => setCreateEncryption(detail.value as "AES256" | "aws:kms")}
                items={[
                  { value: "AES256", label: "Server-side encryption with Amazon S3 managed keys (SSE-S3)" },
                  { value: "aws:kms", label: "Server-side encryption with AWS Key Management Service keys (SSE-KMS)" },
                ]}
              />
            </Container>
          </SpaceBetween>
        </Form>
      </form>
    );
  }

  return (
    <SpaceBetween size="l">
      <Table
        {...bucketsCol.tableProps}
        stickyHeader={false}
        header={
          <Header
            variant="h1"
            counter={bucketsCol.headerCounter}
            info={<AwsInfoLink service="s3" view="buckets" />}
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button iconName="refresh" ariaLabel="Refresh buckets" onClick={() => bucketsQ.refetch()} />
                <Button
                  disabled={!selectedBucket}
                  onClick={() => {
                    if (selectedBucket) copyText(`arn:aws:s3:::${selectedBucket}`, "Bucket ARN");
                  }}
                >
                  Copy ARN
                </Button>
                <Button
                  disabled={!selectedBucket}
                  onClick={() => selectedBucket && setEmptyBucketModal(selectedBucket)}
                >
                  Empty
                </Button>
                <Button
                  disabled={!selectedBucket}
                  onClick={() => selectedBucket && setDeleteBucketModal(selectedBucket)}
                >
                  Delete
                </Button>
                <Button
                  variant="primary"
                  onClick={() => {
                    setBucketName("");
                    setCreateRegion(activeRegion || regions[0] || "us-east-1");
                    setCreatePab({ blockAcls: true, ignoreAcls: true, blockPol: true, restrictPub: true });
                    setCreateVersioning("disabled");
                    setCreateEncryption("AES256");
                    setCreateTags([]);
                    setCreateBucketMode(true);
                  }}
                >
                  Create bucket
                </Button>
              </SpaceBetween>
            }
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="s3" size="md" /><span>General purpose buckets</span></span>
          </Header>
        }
      />

      <AwsConfirmDeleteModal
        visible={emptyBucketModal !== null}
        title="Empty bucket"
        resourceType="bucket"
        resourceNames={emptyBucketModal ? [emptyBucketModal] : []}
        confirmWord="permanently delete"
        warningMessage="Emptying a bucket permanently deletes all objects inside it. This action cannot be undone."
        confirmLabel="Empty"
        loading={busy}
        onDismiss={() => setEmptyBucketModal(null)}
        onConfirm={() => {
          const target = emptyBucketModal;
          if (!target) return;
          void runS3(`Emptied bucket ${target}`, async () => {
            const resp = await apiGet<{ objects: S3ObjectItem[] }>(
              `/api/console/s3/buckets/${encodeURIComponent(target)}/objects`,
            );
            for (const o of resp.objects ?? []) {
              await awsRest("s3", "DeleteObject", "DELETE", `/${encodeURIComponent(target)}/${escapeS3KeyPath(o.Key)}`);
            }
            setEmptyBucketModal(null);
          });
        }}
      />

      <AwsConfirmDeleteModal
        visible={deleteBucketModal !== null}
        title="Delete bucket"
        resourceType="bucket"
        resourceNames={deleteBucketModal ? [deleteBucketModal] : []}
        confirmWord={deleteBucketModal ?? "delete"}
        warningMessage="Deleting a bucket cannot be undone. Make sure the bucket is empty before deleting."
        confirmLabel="Delete bucket"
        loading={busy}
        onDismiss={() => setDeleteBucketModal(null)}
        onConfirm={() => {
          const target = deleteBucketModal;
          if (!target) return;
          void runS3(`Deleted bucket ${target}`, async () => {
            await awsRest("s3", "DeleteBucket", "DELETE", `/${encodeURIComponent(target)}`);
            bucketsCol.setSelectedItems([]);
            setDeleteBucketModal(null);
          });
        }}
      />
    </SpaceBetween>
  );
}
