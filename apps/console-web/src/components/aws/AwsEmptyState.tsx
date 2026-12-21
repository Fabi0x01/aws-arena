import type { ReactNode } from "react";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import SpaceBetween from "@cloudscape-design/components/space-between";

export interface AwsEmptyStateProps {
  title: string;
  subtitle?: ReactNode;
  action?: ReactNode;
  isFiltered?: boolean;
  onClearFilter?: () => void;
}

export function AwsEmptyState({
  title,
  subtitle,
  action,
  isFiltered = false,
  onClearFilter,
}: AwsEmptyStateProps) {
  if (isFiltered) {
    return (
      <Box margin={{ vertical: "xs" }} textAlign="center" color="inherit">
        <SpaceBetween size="m">
          <Box variant="strong" color="inherit">
            No matches
          </Box>
          <Box variant="p" color="inherit">
            We can&apos;t find a match.
          </Box>
          {onClearFilter ? (
            <Button onClick={onClearFilter}>Clear filter</Button>
          ) : null}
        </SpaceBetween>
      </Box>
    );
  }

  return (
    <Box margin={{ vertical: "xs" }} textAlign="center" color="inherit">
      <SpaceBetween size="m">
        <Box variant="strong" color="inherit">
          {title}
        </Box>
        {subtitle ? (
          <Box variant="p" color="inherit">
            {subtitle}
          </Box>
        ) : null}
        {action ?? null}
      </SpaceBetween>
    </Box>
  );
}
