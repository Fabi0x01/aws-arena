import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import {
  useCollection,
  type PropertyFilterOption,
  type PropertyFilterProperty,
  type PropertyFilterQuery,
  type PropertyFilterToken,
  type PropertyFilterTokenGroup,
} from "@cloudscape-design/collection-hooks";
import CollectionPreferences, {
  type CollectionPreferencesProps,
} from "@cloudscape-design/components/collection-preferences";
import Pagination from "@cloudscape-design/components/pagination";
import PropertyFilter, {
  type PropertyFilterProps,
} from "@cloudscape-design/components/property-filter";
import type { TableProps } from "@cloudscape-design/components/table";
import TextFilter from "@cloudscape-design/components/text-filter";
import { AwsEmptyState } from "./aws/AwsEmptyState";

export type AwsFilterValue =
  | string
  | number
  | boolean
  | ReadonlyArray<string>
  | null
  | undefined;

export interface AwsPropertyFilterDef<T> {
  key: string;
  propertyLabel: string;
  groupValuesLabel?: string;
  operators?: ReadonlyArray<PropertyFilterProps.ComparisonOperator>;
  getValue: (item: T) => AwsFilterValue;
}

export interface AwsColumnDef<T> extends TableProps.ColumnDefinition<T> {
  id: string;
  defaultVisible?: boolean;
  alwaysVisible?: boolean;
  sortValue?: (item: T) => string | number;
}

export type AwsActionRule<T> =
  | "always"
  | "single"
  | "multi"
  | ((selected: readonly T[]) => boolean);

export function evalActionRule<T>(
  selected: readonly T[],
  rule: AwsActionRule<T>,
): boolean {
  if (rule === "always") return true;
  if (rule === "single") return selected.length === 1;
  if (rule === "multi") return selected.length >= 1;
  return rule(selected);
}

export const AWS_PROPERTY_FILTER_I18N: PropertyFilterProps.I18nStrings = {
  dismissAriaLabel: "Dismiss",
  clearAriaLabel: "Clear filter",
  groupValuesText: "Values",
  groupPropertiesText: "Properties",
  operatorsText: "Operators",
  operationAndText: "and",
  operationOrText: "or",
  operatorLessText: "Less than",
  operatorLessOrEqualText: "Less than or equal",
  operatorGreaterText: "Greater than",
  operatorGreaterOrEqualText: "Greater than or equal",
  operatorContainsText: "Contains",
  operatorDoesNotContainText: "Does not contain",
  operatorEqualsText: "Equals",
  operatorDoesNotEqualText: "Does not equal",
  operatorStartsWithText: "Starts with",
  operatorDoesNotStartWithText: "Does not start with",
  editTokenHeader: "Edit filter",
  propertyText: "Property",
  operatorText: "Operator",
  valueText: "Value",
  cancelActionText: "Cancel",
  applyActionText: "Apply",
  allPropertiesLabel: "All properties",
  tokenLimitShowMore: "Show more",
  tokenLimitShowFewer: "Show fewer",
  clearFiltersText: "Clear filters",
  tokenOperatorAriaLabel: "Boolean operator",
  removeTokenButtonAriaLabel: (token) =>
    `Remove token ${token.propertyLabel} ${token.operator} ${token.value}`,
  enteredTextLabel: (text) => `Use: "${text}"`,
  groupEditAriaLabel: (group) =>
    `Edit filter group (${group.tokens.map((t) => `${t.propertyLabel} ${t.operator} ${t.value}`).join(` ${group.operationLabel} `)})`,
  tokenEditorTokenActionsAriaLabel: (token) =>
    `Actions for ${token.propertyLabel} ${token.operator} ${token.value}`,
  tokenEditorTokenRemoveAriaLabel: (token) =>
    `Remove ${token.propertyLabel} ${token.operator} ${token.value}`,
  tokenEditorTokenRemoveLabel: "Remove",
  tokenEditorTokenRemoveFromGroupLabel: "Remove from group",
  tokenEditorAddNewTokenLabel: "Add new filter",
  tokenEditorAddTokenActionsAriaLabel: "Add filter actions",
  tokenEditorAddExistingTokenAriaLabel: (token) =>
    `Add existing filter ${token.propertyLabel} ${token.operator} ${token.value}`,
  tokenEditorAddExistingTokenLabel: (token) =>
    `Add ${token.propertyLabel} ${token.operator} ${token.value}`,
  tokenEditorPropertyFilteringAriaLabel: "Property",
  tokenEditorValueFilteringAriaLabel: "Value",
};

interface PersistedTablePrefs {
  pageSize?: number;
  wrapLines?: boolean;
  stripedRows?: boolean;
  contentDisplay?: ReadonlyArray<{ id: string; visible: boolean }>;
  columnWidths?: number[];
}

function readPersistedPrefs(storageKey?: string): PersistedTablePrefs | null {
  if (!storageKey) return null;
  try {
    const raw = window.localStorage.getItem(`arena.console.table.${storageKey}`);
    if (!raw) return null;
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === "object" ? (parsed as PersistedTablePrefs) : null;
  } catch {
    return null;
  }
}

function writePersistedPrefs(storageKey: string | undefined, prefs: PersistedTablePrefs): void {
  if (!storageKey) return;
  try {
    window.localStorage.setItem(`arena.console.table.${storageKey}`, JSON.stringify(prefs));
  } catch {
    // ignore storage quota errors
  }
}

function isTokenGroup(
  entry: PropertyFilterToken | PropertyFilterTokenGroup,
): entry is PropertyFilterTokenGroup {
  return "tokens" in entry && Array.isArray(entry.tokens);
}

function toStringArray(val: AwsFilterValue): string[] {
  if (val === null || val === undefined) return [];
  if (Array.isArray(val)) return val.map((v) => String(v));
  return [String(val)];
}

function compareScalar(rawVal: string, op: string, target: string): boolean {
  const numA = Number(rawVal);
  const numB = Number(target);
  const bothNum =
    rawVal.trim() !== "" &&
    target.trim() !== "" &&
    Number.isFinite(numA) &&
    Number.isFinite(numB);

  const a = rawVal.toLowerCase();
  const b = target.toLowerCase();

  switch (op) {
    case "=":
      return bothNum ? numA === numB : a === b;
    case "!=":
      return bothNum ? numA !== numB : a !== b;
    case ":":
      return a.includes(b);
    case "!:":
      return !a.includes(b);
    case "^":
      return a.startsWith(b);
    case "!^":
      return !a.startsWith(b);
    case ">":
      return bothNum ? numA > numB : a > b;
    case ">=":
      return bothNum ? numA >= numB : a >= b;
    case "<":
      return bothNum ? numA < numB : a < b;
    case "<=":
      return bothNum ? numA <= numB : a <= b;
    default:
      return a.includes(b);
  }
}

function matchValuesWithOperator(
  values: string[],
  operator: string,
  tokenValue: unknown,
): boolean {
  const target = tokenValue === null || tokenValue === undefined ? "" : String(tokenValue);
  if (operator === "!=" || operator === "!:" || operator === "!^") {
    if (values.length === 0) return true;
    return values.every((v) => compareScalar(v, operator, target));
  }
  if (values.length === 0) return false;
  return values.some((v) => compareScalar(v, operator, target));
}

function getItemKey<T>(item: T, trackBy: TableProps.TrackBy<T>): string {
  if (typeof trackBy === "function") return trackBy(item);
  return String((item as Record<string, unknown>)[trackBy] ?? "");
}

function compareSortValues(a: string | number, b: string | number): number {
  if (typeof a === "number" && typeof b === "number") {
    return a - b;
  }
  return String(a).localeCompare(String(b), undefined, { numeric: true, sensitivity: "base" });
}

export interface UseAwsCollectionOptions<T> {
  items: readonly T[];
  columnDefinitions: readonly AwsColumnDef<T>[];
  trackBy: TableProps.TrackBy<T>;
  storageKey?: string;
  selectionType?: "multi" | "single";
  filterMode?: "property" | "text";
  filteringProperties?: readonly AwsPropertyFilterDef<T>[];
  extractTags?: (item: T) => Record<string, string> | undefined;
  freeTextFilter?: (item: T) => string;
  filteringPlaceholder?: string;
  defaultSortingColumnId?: string;
  defaultSortingDescending?: boolean;
  initialPageSize?: number;
  variant?: TableProps.Variant;
  stickyHeader?: boolean;
  resizableColumns?: boolean;
  emptyTitle?: string;
  emptySubtitle?: ReactNode;
  emptyAction?: ReactNode;
  resetKey?: string;
  tableLabel?: string;
  loading?: boolean;
  loadingText?: string;
}

const DEFAULT_OPERATORS: ReadonlyArray<PropertyFilterProps.ComparisonOperator> = [
  "=",
  "!=",
  ":",
  "!:",
];

const EMPTY_QUERY: PropertyFilterQuery = { tokens: [], operation: "and" };

export function useAwsCollection<T>({
  items,
  columnDefinitions,
  trackBy,
  storageKey,
  selectionType = "multi",
  filterMode = "property",
  filteringProperties = [],
  extractTags,
  freeTextFilter,
  filteringPlaceholder,
  defaultSortingColumnId,
  defaultSortingDescending = false,
  initialPageSize = 25,
  variant = "full-page",
  stickyHeader = true,
  resizableColumns = true,
  emptyTitle = "No resources",
  emptySubtitle = "No resources to display.",
  emptyAction,
  resetKey,
  tableLabel,
  loading = false,
  loadingText = "Loading resources",
}: UseAwsCollectionOptions<T>) {
  const initialPersisted = useMemo(() => readPersistedPrefs(storageKey), [storageKey]);

  const hasExplicitAlwaysVisible = useMemo(
    () => columnDefinitions.some((c) => c.alwaysVisible),
    [columnDefinitions],
  );

  const defaultContentDisplay = useMemo<
    ReadonlyArray<CollectionPreferencesProps.ContentDisplayItem>
  >(
    () =>
      columnDefinitions.map((col, idx) => ({
        id: col.id,
        visible:
          col.alwaysVisible || (!hasExplicitAlwaysVisible && idx === 0)
            ? true
            : col.defaultVisible !== false,
      })),
    [columnDefinitions, hasExplicitAlwaysVisible],
  );

  const [pageSize, setPageSize] = useState<number>(
    () => initialPersisted?.pageSize ?? initialPageSize,
  );
  const [wrapLines, setWrapLines] = useState<boolean>(
    () => initialPersisted?.wrapLines ?? false,
  );
  const [stripedRows, setStripedRows] = useState<boolean>(
    () => initialPersisted?.stripedRows ?? false,
  );
  const [contentDisplay, setContentDisplay] = useState<
    ReadonlyArray<CollectionPreferencesProps.ContentDisplayItem>
  >(() => {
    const saved = initialPersisted?.contentDisplay;
    if (!saved || saved.length === 0) return defaultContentDisplay;
    const validIds = new Set(columnDefinitions.map((c) => c.id));
    const merged: CollectionPreferencesProps.ContentDisplayItem[] = saved.filter((entry) =>
      validIds.has(entry.id),
    );
    const seen = new Set(merged.map((e) => e.id));
    for (const def of defaultContentDisplay) {
      if (!seen.has(def.id)) merged.push(def);
    }
    return merged;
  });
  const [columnWidths, setColumnWidths] = useState<number[] | undefined>(
    () => initialPersisted?.columnWidths,
  );

  // Sync persisted preferences when user confirms or resizes columns
  const persistPrefs = useCallback(
    (next: Partial<PersistedTablePrefs>) => {
      if (!storageKey) return;
      const current: PersistedTablePrefs = {
        pageSize,
        wrapLines,
        stripedRows,
        contentDisplay: contentDisplay.map((c) => ({ id: c.id, visible: c.visible })),
        columnWidths,
        ...next,
      };
      writePersistedPrefs(storageKey, current);
    },
    [storageKey, pageSize, wrapLines, stripedRows, contentDisplay, columnWidths],
  );

  // Enrich column definitions with automatic sortingComparator from sortValue and persisted widths
  const enrichedColumns = useMemo<TableProps.ColumnDefinition<T>[]>(() => {
    return columnDefinitions.map((col, idx) => {
      const { defaultVisible: _dv, alwaysVisible: _av, sortValue, ...rest } = col;
      const next: TableProps.ColumnDefinition<T> = { ...rest };
      if (!next.sortingField && !next.sortingComparator && sortValue) {
        next.sortingComparator = (a, b) => compareSortValues(sortValue(a), sortValue(b));
      }
      if (resizableColumns && columnWidths && typeof columnWidths[idx] === "number") {
        next.width = columnWidths[idx];
      }
      return next;
    });
  }, [columnDefinitions, resizableColumns, columnWidths]);

  // Build property definitions (explicit + dynamic tag:<Key> properties)
  const tagKeys = useMemo(() => {
    if (!extractTags) return [] as string[];
    const set = new Set<string>();
    for (const item of items) {
      const tags = extractTags(item);
      if (!tags) continue;
      for (const k of Object.keys(tags)) {
        if (k) set.add(k);
      }
    }
    return Array.from(set).sort((a, b) => a.localeCompare(b));
  }, [items, extractTags]);

  const getterMap = useMemo(() => {
    const map = new Map<string, (item: T) => AwsFilterValue>();
    for (const def of filteringProperties) {
      map.set(def.key, def.getValue);
    }
    if (extractTags) {
      for (const key of tagKeys) {
        map.set(`tag:${key}`, (item: T) => extractTags(item)?.[key]);
      }
    }
    return map;
  }, [filteringProperties, extractTags, tagKeys]);

  const mergedFilteringProperties = useMemo<PropertyFilterProperty[]>(() => {
    const list: PropertyFilterProperty[] = filteringProperties.map((def) => ({
      key: def.key,
      propertyLabel: def.propertyLabel,
      groupValuesLabel: def.groupValuesLabel ?? `${def.propertyLabel} values`,
      operators: [...(def.operators ?? DEFAULT_OPERATORS)],
    }));
    for (const key of tagKeys) {
      list.push({
        key: `tag:${key}`,
        propertyLabel: `Tag: ${key}`,
        groupValuesLabel: `Tag: ${key} values`,
        group: "tags",
        operators: [...DEFAULT_OPERATORS],
      });
    }
    return list;
  }, [filteringProperties, tagKeys]);

  const dynamicFilteringOptions = useMemo<PropertyFilterOption[]>(() => {
    const options: PropertyFilterOption[] = [];
    for (const prop of mergedFilteringProperties) {
      const getter = getterMap.get(prop.key);
      if (!getter) continue;
      const seen = new Set<string>();
      for (const item of items) {
        for (const str of toStringArray(getter(item))) {
          if (str && !seen.has(str)) {
            seen.add(str);
            options.push({ propertyKey: prop.key, value: str });
          }
        }
      }
    }
    return options;
  }, [items, mergedFilteringProperties, getterMap]);

  const freeTextFilterRef = useRef(freeTextFilter);
  freeTextFilterRef.current = freeTextFilter;
  const getterMapRef = useRef(getterMap);
  getterMapRef.current = getterMap;

  const getFreeTextHaystack = useCallback((item: T): string => {
    if (freeTextFilterRef.current) {
      return String(freeTextFilterRef.current(item) ?? "");
    }
    const parts: string[] = [];
    for (const getter of getterMapRef.current.values()) {
      parts.push(...toStringArray(getter(item)));
    }
    if (parts.length > 0) return parts.join(" ");
    return Object.values(item as Record<string, unknown>)
      .filter((v) => v !== null && v !== undefined && typeof v !== "object")
      .map(String)
      .join(" ");
  }, []);

  const matchSingleToken = useCallback(
    (item: T, token: PropertyFilterToken): boolean => {
      if (!token.propertyKey) {
        const hay = getFreeTextHaystack(item);
        return matchValuesWithOperator([hay], token.operator || ":", token.value);
      }
      const getter = getterMapRef.current.get(token.propertyKey);
      if (!getter) return true;
      const values = toStringArray(getter(item));
      return matchValuesWithOperator(values, token.operator || "=", token.value);
    },
    [getFreeTextHaystack],
  );

  const matchEntry = useCallback(
    (item: T, entry: PropertyFilterToken | PropertyFilterTokenGroup): boolean => {
      if (isTokenGroup(entry)) {
        if (entry.tokens.length === 0) return true;
        return entry.operation === "or"
          ? entry.tokens.some((sub) => matchEntry(item, sub))
          : entry.tokens.every((sub) => matchEntry(item, sub));
      }
      return matchSingleToken(item, entry);
    },
    [matchSingleToken],
  );

  const propertyFilteringFn = useCallback(
    (item: T, query: PropertyFilterQuery): boolean => {
      const entries =
        query.tokenGroups && query.tokenGroups.length > 0
          ? query.tokenGroups
          : query.tokens;
      if (!entries || entries.length === 0) return true;
      return query.operation === "or"
        ? entries.some((entry) => matchEntry(item, entry))
        : entries.every((entry) => matchEntry(item, entry));
    },
    [matchEntry],
  );

  const defaultSortingState = useMemo(() => {
    if (!defaultSortingColumnId) return undefined;
    const col = enrichedColumns.find((c) => c.id === defaultSortingColumnId);
    if (!col || (!col.sortingField && !col.sortingComparator)) return undefined;
    return {
      sortingColumn: col,
      isDescending: defaultSortingDescending,
    };
  }, [defaultSortingColumnId, defaultSortingDescending, enrichedColumns]);

  const collection = useCollection<T>([...items], {
    filtering:
      filterMode === "text"
        ? {
            filteringFunction: (item, text) => {
              const q = text.trim().toLowerCase();
              if (!q) return true;
              return getFreeTextHaystack(item).toLowerCase().includes(q);
            },
          }
        : undefined,
    propertyFiltering:
      filterMode === "property"
        ? {
            filteringProperties: mergedFilteringProperties,
            filteringOptions: dynamicFilteringOptions,
            filteringFunction: propertyFilteringFn,
            defaultQuery: EMPTY_QUERY,
          }
        : undefined,
    sorting: defaultSortingState ? { defaultState: defaultSortingState } : {},
    pagination: { pageSize },
    selection: {
      trackBy,
      keepSelection: false,
    },
  });

  // Reset pagination & selection when resetKey changes (e.g., region or view switch)
  const prevResetKeyRef = useRef<string | undefined>(resetKey);
  useEffect(() => {
    if (prevResetKeyRef.current !== resetKey) {
      prevResetKeyRef.current = resetKey;
      collection.actions.setCurrentPage(1);
      collection.actions.setSelectedItems([]);
    }
  }, [resetKey, collection.actions]);

  const selectedItems = (collection.collectionProps.selectedItems ?? []) as T[];
  const filteredItemsCount = collection.filteredItemsCount ?? items.length;

  const isFiltered =
    filterMode === "property"
      ? (collection.propertyFilterProps.query.tokens.length > 0 ||
          (collection.propertyFilterProps.query.tokenGroups?.length ?? 0) > 0)
      : collection.filterProps.filteringText.trim().length > 0;

  const clearFilters = useCallback(() => {
    collection.actions.setPropertyFiltering(EMPTY_QUERY);
    collection.actions.setFiltering("");
    collection.actions.setCurrentPage(1);
  }, [collection.actions]);

  const headerCounter =
    selectedItems.length > 0
      ? `(${selectedItems.length}/${filteredItemsCount})`
      : isFiltered && filteredItemsCount !== items.length
        ? `(${filteredItemsCount}/${items.length})`
        : `(${filteredItemsCount})`;

  const contentDisplayOptions = useMemo<
    ReadonlyArray<CollectionPreferencesProps.ContentDisplayOption>
  >(
    () =>
      columnDefinitions.map((col, idx) => ({
        id: col.id,
        label: typeof col.header === "string" ? col.header : col.id,
        alwaysVisible: col.alwaysVisible || (!hasExplicitAlwaysVisible && idx === 0),
      })),
    [columnDefinitions, hasExplicitAlwaysVisible],
  );

  const filterControl =
    filterMode === "property" ? (
      <PropertyFilter
        {...collection.propertyFilterProps}
        i18nStrings={AWS_PROPERTY_FILTER_I18N}
        filteringPlaceholder={filteringPlaceholder ?? "Find resources by property or tag"}
        filteringAriaLabel={filteringPlaceholder ?? "Filter resources"}
        countText={`${filteredItemsCount} match${filteredItemsCount === 1 ? "" : "es"}`}
        enableTokenGroups
        customGroupsText={
          tagKeys.length > 0
            ? [{ group: "tags", properties: "Tags", values: "Tag values" }]
            : undefined
        }
      />
    ) : (
      <TextFilter
        {...collection.filterProps}
        filteringPlaceholder={filteringPlaceholder ?? "Find resources"}
        countText={`${filteredItemsCount} match${filteredItemsCount === 1 ? "" : "es"}`}
      />
    );

  const paginationControl = (
    <Pagination
      {...collection.paginationProps}
      ariaLabels={{
        nextPageLabel: "Next page",
        previousPageLabel: "Previous page",
        pageLabel: (pageNumber) =>
          `Page ${pageNumber} of ${Math.max(1, collection.paginationProps.pagesCount)}`,
      }}
    />
  );

  const preferencesControl = (
    <CollectionPreferences
      title="Preferences"
      confirmLabel="Confirm"
      cancelLabel="Cancel"
      preferences={{
        pageSize,
        wrapLines,
        stripedRows,
        contentDisplay,
      }}
      pageSizePreference={{
        title: "Page size",
        options: [
          { value: 10, label: "10 resources" },
          { value: 25, label: "25 resources" },
          { value: 50, label: "50 resources" },
          { value: 100, label: "100 resources" },
        ],
      }}
      wrapLinesPreference={{
        label: "Wrap lines",
        description: "Select to see all the text and wrap the lines",
      }}
      stripedRowsPreference={{
        label: "Striped rows",
        description: "Select to add alternating shaded rows",
      }}
      contentDisplayPreference={{
        title: "Column preferences",
        description: "Customize the columns visibility and order.",
        options: contentDisplayOptions,
      }}
      onConfirm={({ detail }) => {
        const patch: Partial<PersistedTablePrefs> = {};
        if (detail.pageSize !== undefined) {
          setPageSize(detail.pageSize);
          patch.pageSize = detail.pageSize;
          collection.actions.setCurrentPage(1);
        }
        if (typeof detail.wrapLines === "boolean") {
          setWrapLines(detail.wrapLines);
          patch.wrapLines = detail.wrapLines;
        }
        if (typeof detail.stripedRows === "boolean") {
          setStripedRows(detail.stripedRows);
          patch.stripedRows = detail.stripedRows;
        }
        if (detail.contentDisplay) {
          setContentDisplay(detail.contentDisplay);
          patch.contentDisplay = detail.contentDisplay.map((c) => ({
            id: c.id,
            visible: c.visible,
          }));
        }
        persistPrefs(patch);
      }}
    />
  );

  const emptyNode = (
    <AwsEmptyState
      title={emptyTitle}
      subtitle={emptySubtitle}
      action={emptyAction}
      isFiltered={isFiltered}
      onClearFilter={clearFilters}
    />
  );

  const handleColumnWidthsChange: TableProps["onColumnWidthsChange"] = ({ detail }) => {
    const widths = [...detail.widths];
    setColumnWidths(widths);
    persistPrefs({ columnWidths: widths });
  };

  const setSelectedItems = useCallback(
    (next: readonly T[]) => {
      collection.actions.setSelectedItems(next);
    },
    [collection.actions],
  );

  const filteredItems = useMemo(
    () => collection.allPageItems as T[],
    [collection.allPageItems],
  );

  const tableProps: Omit<TableProps<T>, "header"> = {
    ...collection.collectionProps,
    items: collection.items,
    columnDefinitions: enrichedColumns,
    trackBy,
    selectionType,
    selectedItems,
    variant,
    stickyHeader,
    resizableColumns,
    wrapLines,
    stripedRows,
    columnDisplay: contentDisplay,
    onColumnWidthsChange: resizableColumns ? handleColumnWidthsChange : undefined,
    filter: filterControl,
    pagination: paginationControl,
    preferences: preferencesControl,
    empty: emptyNode,
    loading,
    loadingText,
    ariaLabels: {
      tableLabel,
      selectionGroupLabel: "Items selection",
      allItemsSelectionLabel: ({ selectedItems: sel }) =>
        `${sel.length} ${sel.length === 1 ? "item" : "items"} selected`,
      itemSelectionLabel: (_data, item) => `Select ${getItemKey(item, trackBy)}`,
      resizerRoleDescription: "resize button",
      resizerTooltipText: "Drag or use arrows to resize column",
    },
  };

  return {
    tableProps,
    items: collection.items as T[],
    filteredItems,
    selectedItems,
    setSelectedItems,
    headerCounter,
    isFiltered,
    clearFilters,
    propertyFilterQuery: collection.propertyFilterProps.query,
    setPropertyFilterQuery: collection.actions.setPropertyFiltering,
    filteringText: collection.filterProps.filteringText,
    setFilteringText: collection.actions.setFiltering,
    actions: collection.actions,
    filterControl,
    paginationControl,
    preferencesControl,
  };
}
