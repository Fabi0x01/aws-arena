import { useMemo, useState, type ReactNode } from "react";
import AttributeEditor from "@cloudscape-design/components/attribute-editor";
import Box from "@cloudscape-design/components/box";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Table from "@cloudscape-design/components/table";
import TextFilter from "@cloudscape-design/components/text-filter";
import { AwsEmptyState } from "./AwsEmptyState";

export interface AwsTagItem {
  key: string;
  value: string;
}

export interface AwsTagsEditorProps {
  items: AwsTagItem[];
  onChange: (items: AwsTagItem[]) => void;
  maxTags?: number;
  addButtonText?: string;
}

export function AwsTagsEditor({
  items,
  onChange,
  maxTags = 50,
  addButtonText = "Add new tag",
}: AwsTagsEditorProps) {
  const keyCounts = useMemo(() => {
    const counts = new Map<string, number>();
    for (const item of items) {
      const k = item.key.trim();
      if (!k) continue;
      counts.set(k, (counts.get(k) ?? 0) + 1);
    }
    return counts;
  }, [items]);

  const remaining = Math.max(0, maxTags - items.length);

  return (
    <AttributeEditor<AwsTagItem>
      items={items}
      addButtonText={addButtonText}
      removeButtonText="Remove"
      disableAddButton={items.length >= maxTags}
      empty={
        <Box color="text-body-secondary">
          No tags associated with the resource.
        </Box>
      }
      additionalInfo={`You can add up to ${remaining} more ${remaining === 1 ? "tag" : "tags"}.`}
      onAddButtonClick={() => onChange([...items, { key: "", value: "" }])}
      onRemoveButtonClick={({ detail }) =>
        onChange(items.filter((_, idx) => idx !== detail.itemIndex))
      }
      definition={[
        {
          label: "Key",
          constraintText: "Maximum 128 characters.",
          control: (item, itemIndex) => (
            <Input
              value={item.key}
              placeholder="Enter key"
              ariaLabel={`Tag key ${itemIndex + 1}`}
              onChange={({ detail }) => {
                const next = items.map((row, idx) =>
                  idx === itemIndex ? { ...row, key: detail.value } : row,
                );
                onChange(next);
              }}
            />
          ),
          errorText: (item) => {
            const trimmed = item.key.trim();
            if (item.key.length > 128) {
              return "Tag key must be 128 characters or fewer.";
            }
            if (trimmed && (keyCounts.get(trimmed) ?? 0) > 1) {
              return "Duplicate tag key.";
            }
            return null;
          },
        },
        {
          label: "Value - optional",
          constraintText: "Maximum 256 characters.",
          control: (item, itemIndex) => (
            <Input
              value={item.value}
              placeholder="Enter value"
              ariaLabel={`Tag value ${itemIndex + 1}`}
              onChange={({ detail }) => {
                const next = items.map((row, idx) =>
                  idx === itemIndex ? { ...row, value: detail.value } : row,
                );
                onChange(next);
              }}
            />
          ),
          errorText: (item) => {
            if (item.value.length > 256) {
              return "Tag value must be 256 characters or fewer.";
            }
            return null;
          },
        },
      ]}
      i18nStrings={{
        itemRemovedAriaLive: "Tag removed",
        errorIconAriaLabel: "Error",
      }}
      removeButtonAriaLabel={(item) => `Remove tag ${item.key || "row"}`}
    />
  );
}

export interface AwsTagsTableProps {
  tags: AwsTagItem[] | Record<string, string> | undefined;
  actions?: ReactNode;
  headerDescription?: ReactNode;
  emptyAction?: ReactNode;
}

export function AwsTagsTable({
  tags,
  actions,
  headerDescription,
  emptyAction,
}: AwsTagsTableProps) {
  const [filterText, setFilterText] = useState("");
  const [sortField, setSortField] = useState<"key" | "value">("key");
  const [sortDesc, setSortDesc] = useState(false);

  const normalized = useMemo<AwsTagItem[]>(() => {
    if (!tags) return [];
    if (Array.isArray(tags)) return tags;
    return Object.entries(tags).map(([key, value]) => ({ key, value }));
  }, [tags]);

  const filteredAndSorted = useMemo(() => {
    const q = filterText.trim().toLowerCase();
    const list = q
      ? normalized.filter(
          (t) =>
            t.key.toLowerCase().includes(q) ||
            t.value.toLowerCase().includes(q),
        )
      : [...normalized];
    list.sort((a, b) => {
      const av = a[sortField].toLowerCase();
      const bv = b[sortField].toLowerCase();
      const cmp = av.localeCompare(bv);
      return sortDesc ? -cmp : cmp;
    });
    return list;
  }, [normalized, filterText, sortField, sortDesc]);

  const columnDefinitions = useMemo(
    () => [
      {
        id: "key",
        header: "Key",
        sortingField: "key",
        cell: (t: AwsTagItem) => <span className="aws-mono">{t.key}</span>,
      },
      {
        id: "value",
        header: "Value",
        sortingField: "value",
        cell: (t: AwsTagItem) => t.value || "—",
      },
    ],
    [],
  );

  const activeSortingColumn =
    columnDefinitions.find((c) => c.sortingField === sortField) ??
    columnDefinitions[0];

  return (
    <Table
      variant="embedded"
      items={filteredAndSorted}
      trackBy="key"
      resizableColumns
      sortingColumn={activeSortingColumn}
      sortingDescending={sortDesc}
      onSortingChange={({ detail }) => {
        const nextField =
          detail.sortingColumn.sortingField === "value" ? "value" : "key";
        setSortField(nextField);
        setSortDesc(Boolean(detail.isDescending));
      }}
      header={
        <Header
          variant="h2"
          counter={`(${normalized.length})`}
          description={headerDescription}
          actions={actions}
        >
          Tags
        </Header>
      }
      filter={
        <TextFilter
          filteringPlaceholder="Find tags"
          filteringText={filterText}
          onChange={({ detail }) => setFilterText(detail.filteringText)}
          countText={`${filteredAndSorted.length} match${filteredAndSorted.length === 1 ? "" : "es"}`}
        />
      }
      columnDefinitions={columnDefinitions}
      empty={
        <AwsEmptyState
          title="No tags"
          subtitle="No tags associated with this resource."
          action={emptyAction}
          isFiltered={filterText.trim().length > 0}
          onClearFilter={() => setFilterText("")}
        />
      }
    />
  );
}
