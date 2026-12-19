import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import Header from "@cloudscape-design/components/header";
import SpaceBetween from "@cloudscape-design/components/space-between";
import type { ScenarioSummary } from "../api";

interface ScenarioCardProps {
  scenario: ScenarioSummary;
  launching: boolean;
  onStart: (id: string) => void;
}

export function ScenarioCard({ scenario, launching, onStart }: ScenarioCardProps) {
  return (
    <Container
      header={
        <Header
          variant="h2"
          actions={
            <Button variant="primary" loading={launching} onClick={() => onStart(scenario.id)}>
              Start Scenario
            </Button>
          }
        >
          {scenario.title}
        </Header>
      }
    >
      <SpaceBetween size="xs">
        <SpaceBetween direction="horizontal" size="xs">
          <Badge color="blue">{scenario.domain}</Badge>
          <Badge color="grey">{scenario.difficulty}</Badge>
        </SpaceBetween>
        <Box>{scenario.summary}</Box>
      </SpaceBetween>
    </Container>
  );
}
