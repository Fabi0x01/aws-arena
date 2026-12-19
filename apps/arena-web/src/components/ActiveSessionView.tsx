import { useState } from "react";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import Header from "@cloudscape-design/components/header";
import SpaceBetween from "@cloudscape-design/components/space-between";
import type { CheckResult, ScenarioSummary, Session } from "../api";
import { CheckVerdictPanel } from "./CheckVerdictPanel";

interface ActiveSessionViewProps {
  session: Session;
  scenario?: ScenarioSummary;
  cliEnv: string;
  results: CheckResult[];
  allPassed: boolean | null;
  onCheck: () => void;
  onStop: () => void;
  onRevealHint: (index: number) => Promise<string>;
}

export function ActiveSessionView({
  session,
  scenario,
  cliEnv,
  results,
  allPassed,
  onCheck,
  onStop,
  onRevealHint,
}: ActiveSessionViewProps) {
  const [hints, setHints] = useState<string[]>([]);

  const revealNext = async () => {
    const h = await onRevealHint(hints.length);
    if (h) setHints((prev) => [...prev, h]);
  };

  return (
    <SpaceBetween size="l">
      <Container
        header={
          <Header
            variant="h1"
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button href={session.console_url} target="_blank" variant="primary">
                  Open Cloud Console
                </Button>
                <Button onClick={onCheck}>Check</Button>
                <Button onClick={onStop}>Stop Session</Button>
              </SpaceBetween>
            }
          >
            {scenario ? scenario.title : "Free Sandbox Session"}
          </Header>
        }
      >
        <SpaceBetween size="m">
          {scenario?.briefing && <Alert type="info" header="Incident Briefing">{scenario.briefing}</Alert>}
          <Box>
            <strong>Console URL:</strong>{" "}
            <a href={session.console_url} target="_blank" rel="noreferrer">
              {session.console_url}
            </a>
          </Box>
          <Box>
            <strong>CLI Environment:</strong>
            <pre style={{ background: "#0f1b2a", color: "#e6edf3", padding: 12, borderRadius: 4, overflowX: "auto" }}>
              {cliEnv}
            </pre>
          </Box>
          {scenario && scenario.hints && hints.length < scenario.hints.length && (
            <Button onClick={revealNext}>Reveal Hint ({hints.length + 1}/{scenario.hints.length})</Button>
          )}
          {hints.map((h, i) => (
            <Alert key={i} type="warning" header={`Hint ${i + 1}`}>
              {h}
            </Alert>
          ))}
        </SpaceBetween>
      </Container>
      <CheckVerdictPanel results={results} allPassed={allPassed} />
    </SpaceBetween>
  );
}
