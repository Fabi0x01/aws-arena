import { useMemo, useState, type ReactNode } from "react";
import Box from "@cloudscape-design/components/box";
import CollectionPreferences from "@cloudscape-design/components/collection-preferences";
import Pagination from "@cloudscape-design/components/pagination";
import TextFilter from "@cloudscape-design/components/text-filter";
import { ResourceIcon, type ResourceIconType } from "../icons/ResourceIcons";

export interface UseResourceCollectionOptions<T> {
  items: T[];
  filterText: (item: T) => string;
  initialPageSize?: number;
}

export function useResourceCollection<T>({
  items,
  filterText,
  initialPageSize = 10,
}: UseResourceCollectionOptions<T>) {
  const [filteringText, setFilteringText] = useState("");
  const [currentPageIndex, setCurrentPageIndex] = useState(1);
  const [pageSize, setPageSize] = useState(initialPageSize);

  const filteredItems = useMemo(() => {
    const q = filteringText.trim().toLowerCase();
    if (!q) return items;
    return items.filter((it) => filterText(it).toLowerCase().includes(q));
  }, [items, filteringText, filterText]);

  const pagesCount = Math.max(1, Math.ceil(filteredItems.length / pageSize));
  const safePage = Math.min(currentPageIndex, pagesCount);
  const pageItems = useMemo(() => {
    const start = (safePage - 1) * pageSize;
    return filteredItems.slice(start, start + pageSize);
  }, [filteredItems, safePage, pageSize]);

  return {
    filteringText,
    setFilteringText: (v: string) => {
      setFilteringText(v);
      setCurrentPageIndex(1);
    },
    currentPageIndex: safePage,
    setCurrentPageIndex,
    pageSize,
    setPageSize: (n: number) => {
      setPageSize(n);
      setCurrentPageIndex(1);
    },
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
        preferences={{ pageSize }}
        pageSizePreference={{
          title: "Page size",
          options: [
            { value: 10, label: "10 resources" },
            { value: 25, label: "25 resources" },
            { value: 50, label: "50 resources" },
          ],
        }}
        onConfirm={({ detail }) => {
          if (detail.pageSize) {
            setPageSize(detail.pageSize);
            setCurrentPageIndex(1);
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
