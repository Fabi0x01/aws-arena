import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import Box from "@cloudscape-design/components/box";
import CollectionPreferences from "@cloudscape-design/components/collection-preferences";
import Pagination from "@cloudscape-design/components/pagination";
import TextFilter from "@cloudscape-design/components/text-filter";
import { ResourceIcon, type ResourceIconType } from "../icons/ResourceIcons";

export interface ResourceColumnPreferenceOption {
  id: string;
  label: string;
  alwaysVisible?: boolean;
}

export interface UseResourceCollectionOptions<T> {
  items: T[];
  filterText: (item: T) => string;
  initialPageSize?: number;
  resetKey?: string;
  columnDefinitions?: ReadonlyArray<{ id?: string; header?: ReactNode }>;
  visibleContentOptions?: ReadonlyArray<ResourceColumnPreferenceOption>;
  initialVisibleContent?: ReadonlyArray<string>;
  initialWrapLines?: boolean;
  initialStripedRows?: boolean;
}

export function useResourceCollection<T>({
  items,
  filterText,
  initialPageSize = 10,
  resetKey,
  columnDefinitions,
  visibleContentOptions,
  initialVisibleContent,
  initialWrapLines = false,
  initialStripedRows = false,
}: UseResourceCollectionOptions<T>) {
  const [filteringText, setFilteringTextState] = useState("");
  const [currentPageIndex, setCurrentPageIndex] = useState(1);
  const [pageSize, setPageSizeState] = useState(initialPageSize);
  const [wrapLines, setWrapLines] = useState(initialWrapLines);
  const [stripedRows, setStripedRows] = useState(initialStripedRows);
  const derivedVisibleOptions = useMemo<ResourceColumnPreferenceOption[]>(() => {
    if (visibleContentOptions && visibleContentOptions.length > 0) {
      return [...visibleContentOptions];
    }
    if (columnDefinitions && columnDefinitions.length > 0) {
      return columnDefinitions
        .filter(
          (col): col is { id: string; header?: ReactNode } =>
            typeof col.id === "string" && col.id.length > 0 && col.header !== undefined,
        )
        .map((col, idx) => ({
          id: col.id,
          label: typeof col.header === "string" ? col.header : col.id,
          ...(idx === 0 ? { alwaysVisible: true } : {}),
        }));
    }
    return [];
  }, [visibleContentOptions, columnDefinitions]);
  const [visibleContent, setVisibleContent] = useState<string[]>(() =>
    initialVisibleContent ? [...initialVisibleContent] : derivedVisibleOptions.map((o) => o.id),
  );
  const filterTextRef = useRef(filterText);
  filterTextRef.current = filterText;

  useEffect(() => {
    if (derivedVisibleOptions.length === 0) return;
    setVisibleContent((prev) => {
      if (prev.length > 0) return prev;
      return initialVisibleContent ? [...initialVisibleContent] : derivedVisibleOptions.map((o) => o.id);
    });
  }, [derivedVisibleOptions, initialVisibleContent]);

  useEffect(() => {
    setCurrentPageIndex(1);
  }, [resetKey]);

  const setFilteringText = useCallback((v: string) => {
    setFilteringTextState(v);
    setCurrentPageIndex(1);
  }, []);

  const setPageSize = useCallback((n: number) => {
    setPageSizeState(n);
    setCurrentPageIndex(1);
  }, []);

  const filteredItems = useMemo(() => {
    const q = filteringText.trim().toLowerCase();
    if (!q) return items;
    return items.filter((it) => String(filterTextRef.current(it) ?? "").toLowerCase().includes(q));
  }, [items, filteringText]);

  const pagesCount = Math.max(1, Math.ceil(filteredItems.length / pageSize));
  const safePage = Math.min(currentPageIndex, pagesCount);
  const pageItems = useMemo(() => {
    const start = (safePage - 1) * pageSize;
    return filteredItems.slice(start, start + pageSize);
  }, [filteredItems, safePage, pageSize]);

  return {
    filteringText,
    setFilteringText,
    currentPageIndex: safePage,
    setCurrentPageIndex,
    pageSize,
    setPageSize,
    wrapLines,
    setWrapLines,
    stripedRows,
    setStripedRows,
    visibleContent,
    setVisibleContent,
    filteredItems,
    pageItems,
    pagesCount,
    filterControl: (placeholder = "Filter resources") => (
      <TextFilter
        filteringPlaceholder={placeholder}
        filteringText={filteringText}
        onChange={({ detail }) => {
          setFilteringText(detail.filteringText);
          setCurrentPageIndex(1);
        }}
        countText={`${filteredItems.length} match${filteredItems.length === 1 ? "" : "es"}`}
      />
    ),
    paginationControl: () =>
      pagesCount > 1 || items.length > 0 ? (
        <Pagination
          currentPageIndex={safePage}
          pagesCount={pagesCount}
          ariaLabels={{
            nextPageLabel: "Next page",
            previousPageLabel: "Previous page",
            pageLabel: (pageNumber) => `Page ${pageNumber} of ${pagesCount}`,
          }}
          onChange={({ detail }) => setCurrentPageIndex(detail.currentPageIndex)}
        />
      ) : null,
    preferencesControl: () => (
      <CollectionPreferences
        title="Preferences"
        confirmLabel="Confirm"
        cancelLabel="Cancel"
        preferences={{
          pageSize,
          wrapLines,
          stripedRows,
          ...(derivedVisibleOptions.length > 0 ? { visibleContent } : {}),
        }}
        pageSizePreference={{
          title: "Page size",
          options: [
            { value: 10, label: "10 resources" },
            { value: 25, label: "25 resources" },
            { value: 50, label: "50 resources" },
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
        {...(derivedVisibleOptions.length > 0
          ? {
              visibleContentPreference: {
                title: "Select visible columns",
                options: [
                  {
                    label: "Table properties",
                    options: derivedVisibleOptions,
                  },
                ],
              },
            }
          : {})}
        onConfirm={({ detail }) => {
          if (detail.pageSize) {
            setPageSize(detail.pageSize);
            setCurrentPageIndex(1);
          }
          if (typeof detail.wrapLines === "boolean") {
            setWrapLines(detail.wrapLines);
          }
          if (typeof detail.stripedRows === "boolean") {
            setStripedRows(detail.stripedRows);
          }
          if (detail.visibleContent) {
            setVisibleContent([...detail.visibleContent]);
          }
        }}
      />
    ),
  };
}

export function ResourceLabel({
  type,
  name,
  subtext,
  children,
}: {
  type: ResourceIconType;
  name?: ReactNode;
  subtext?: string;
  children?: ReactNode;
}) {
  return (
    <span className="aws-res-cell">
      <ResourceIcon type={type} size={17} />
      <span className="aws-res-cell-text">
        <span>{children ?? name}</span>
        {subtext && (
          <Box variant="small" color="text-body-secondary">
            {subtext}
          </Box>
        )}
      </span>
    </span>
  );
}
