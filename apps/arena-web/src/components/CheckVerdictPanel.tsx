import Box from "@cloudscape-design/components/box";
import Container from "@cloudscape-design/components/container";
import Header from "@cloudscape-design/components/header";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import SpaceBetween from "@cloudscape-design/components/space-between";
import type { CheckResult } from "../api";

export function CheckVerdictPanel({ results, allPassed }: { results: CheckResult[]; allPassed: boolean | null }) {
  if (results.length === 0) return null;
  return (
    <Container
      header={
        <Header
          variant="h2"
          info={
            allPassed === null ? undefined : allPassed ? (
              <StatusIndicator type="success">All checks passed</StatusIndicator>
            ) : (
              <StatusIndicator type="error">Needs fixes</StatusIndicator>
            )
          }
        >
          Verification Results
        </Header>
      }
    >
      <SpaceBetween size="xs">
        {results.map((r) => (
          <Box key={r.id}>
            <StatusIndicator type={r.status === "PASS" ? "success" : "error"}>
              {r.label}
            </StatusIndicator>{" "}
            <Box variant="small" color="text-body-secondary">
              {r.evidence}
            </Box>
          </Box>
        ))}
      </SpaceBetween>
    </Container>
  );
}
