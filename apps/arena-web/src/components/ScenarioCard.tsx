import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import Header from "@cloudscape-design/components/header";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import type { ScenarioSummary } from "../api";

interface ScenarioCardProps {
  scenario: ScenarioSummary;
  solved?: boolean;
  launching: boolean;
  onStart: (id: string) => void;
  onDelete?: (id: string) => void;
}

export function ScenarioCard({ scenario, solved = false, launching, onStart, onDelete }: ScenarioCardProps) {
  const isCustom = scenario.source === "ai-studio" || scenario.source === "custom";
  const diffColor = scenario.difficulty === "hard" ? "red" : scenario.difficulty === "easy" ? "green" : "grey";

  return (
    <Container
      header={
        <Header
          variant="h2"
          actions={
            <SpaceBetween direction="horizontal" size="xs">
              {solved && <StatusIndicator type="success">Solved</StatusIndicator>}
              {isCustom && onDelete && (
                <Button onClick={() => onDelete(scenario.id)}>Delete</Button>
              )}
              <Button variant="primary" loading={launching} onClick={() => onStart(scenario.id)}>
                Start Scenario
              </Button>
            </SpaceBetween>
          }
        >
          {scenario.title}
        </Header>
      }
    >
      <SpaceBetween size="xs">
        <SpaceBetween direction="horizontal" size="xs">
          <Badge color="blue">{scenario.domain}</Badge>
          <Badge color={diffColor}>{scenario.difficulty}</Badge>
          {(scenario.cert_tracks ?? []).map((track) => (
            <Badge key={track}>{track}</Badge>
          ))}
          <Badge color="grey">{scenario.estimated_minutes ?? 15} min</Badge>
          {isCustom && (
            <Badge color={scenario.source === "ai-studio" ? "green" : "grey"}>
              {scenario.source === "ai-studio" ? "AI Studio" : "Custom"}
            </Badge>
          )}
          {scenario.proveout_status === "passed" && (
            <StatusIndicator type="success">Proven</StatusIndicator>
          )}
        </SpaceBetween>
        <Box>{scenario.summary}</Box>
      </SpaceBetween>
    </Container>
  );
}
