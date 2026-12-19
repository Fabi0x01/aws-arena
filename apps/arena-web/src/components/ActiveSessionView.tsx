import { useState } from "react";
import Alert from "@cloudscape-design/components/alert";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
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
  const [revealingHint, setRevealingHint] = useState(false);
  const [hintErr, setHintErr] = useState<string | null>(null);

  const revealNext = async () => {
    if (revealingHint) return;
    setRevealingHint(true);
    setHintErr(null);
    try {
      const h = await onRevealHint(hints.length);
      if (h) setHints((prev) => [...prev, h]);
    } catch (e) {
      setHintErr(String(e));
    } finally {
      setRevealingHint(false);
    }
  };

  return (
    <SpaceBetween size="l">
      {allPassed === true && (
        <Alert type="success" header="Scenario Solved!">
          All deterministic checks passed. Stop this session when ready to return to the Scenario Bank.
        </Alert>
      )}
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
          {scenario && (
            <SpaceBetween direction="horizontal" size="xs">
              <Badge color="blue">{scenario.domain}</Badge>
              <Badge color="grey">{scenario.difficulty}</Badge>
              {(scenario.cert_tracks ?? []).map((t) => (
                <Badge key={t}>{t}</Badge>
              ))}
              <Badge color="grey">{scenario.estimated_minutes ?? 15} min</Badge>
            </SpaceBetween>
          )}
          {scenario?.briefing && <Alert type="info" header="Incident Briefing">{scenario.briefing}</Alert>}
          <Box>
            <strong>Console URL:</strong>{" "}
            <a href={session.console_url} target="_blank" rel="noreferrer">
              {session.console_url}
            </a>
          </Box>
          <Box>
            <SpaceBetween size="xs">
              <SpaceBetween direction="horizontal" size="xs">
                <strong>CLI Environment:</strong>
                <CopyToClipboard
                  textToCopy={cliEnv}
                  copyButtonText="Copy CLI env"
                  copySuccessText="Copied"
                  copyErrorText="Copy failed"
                  variant="button"
                />
              </SpaceBetween>
              <pre style={{ background: "#0f1b2a", color: "#e6edf3", padding: 12, borderRadius: 4, overflowX: "auto", margin: 0 }}>
                {cliEnv}
              </pre>
            </SpaceBetween>
          </Box>
          {hintErr && (
            <Alert type="error" dismissible onDismiss={() => setHintErr(null)}>
              {hintErr}
            </Alert>
          )}
          {scenario && scenario.hints && hints.length < scenario.hints.length && (
            <Button loading={revealingHint} onClick={revealNext}>Reveal Hint ({hints.length + 1}/{scenario.hints.length})</Button>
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
