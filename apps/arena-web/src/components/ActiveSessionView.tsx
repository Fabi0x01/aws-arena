import { useEffect, useState } from "react";
import Alert from "@cloudscape-design/components/alert";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
import Header from "@cloudscape-design/components/header";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import type { CheckResult, ScenarioSummary, Session } from "../api";
import { CheckVerdictPanel } from "./CheckVerdictPanel";
import { SnapshotsPanel } from "./SnapshotsPanel";

interface ActiveSessionViewProps {
  session: Session;
  scenario?: ScenarioSummary;
  cliEnv: string;
  results: CheckResult[];
  allPassed: boolean | null;
  warnings?: string[];
  onCheck: () => void;
  onStop: () => void;
  onPause?: () => Promise<void> | void;
  onDestroy?: (id: string) => Promise<void> | void;
  onRevealHint: (index: number) => Promise<string>;
}

export function ActiveSessionView({
  session,
  scenario,
  cliEnv,
  results,
  allPassed,
  warnings = [],
  onCheck,
  onStop,
  onPause,
  onDestroy,
  onRevealHint,
}: ActiveSessionViewProps) {
  const [hints, setHints] = useState<string[]>([]);
  const [revealingHint, setRevealingHint] = useState(false);
  const [hintErr, setHintErr] = useState<string | null>(null);
  const [pausing, setPausing] = useState(false);
  const [destroyOpen, setDestroyOpen] = useState(false);
  const [destroying, setDestroying] = useState(false);
  const [dismissedWarnings, setDismissedWarnings] = useState(false);

  useEffect(() => {
    setDismissedWarnings(false);
  }, [session.id, warnings]);

  const isPersistent = Boolean(session.persistent);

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

  const handlePause = async () => {
    if (!onPause || pausing) return;
    setPausing(true);
    try {
      await onPause();
    } finally {
      setPausing(false);
    }
  };

  const handleConfirmDestroy = async () => {
    if (!onDestroy || destroying) return;
    setDestroying(true);
    try {
      await onDestroy(session.id);
      setDestroyOpen(false);
    } finally {
      setDestroying(false);
    }
  };

  const title = scenario
    ? scenario.title
    : isPersistent && session.name
      ? session.name
      : "Free Sandbox Session";

  return (
    <SpaceBetween size="l">
      {warnings.length > 0 && !dismissedWarnings && (
        <Alert
          type="warning"
          dismissible
          onDismiss={() => setDismissedWarnings(true)}
          header="Session Warnings"
        >
          <ul style={{ margin: 0, paddingLeft: 18 }}>
            {warnings.map((w, i) => (
              <li key={i}>{w}</li>
            ))}
          </ul>
        </Alert>
      )}
      {allPassed === true && (
        <Alert type="success" header="Scenario Solved!">
          {isPersistent
            ? "All deterministic checks passed. Pause or destroy this persistent sandbox when ready."
            : "All deterministic checks passed. Stop this session when ready to return to the Scenario Bank."}
        </Alert>
      )}
      <Container
        header={
          <Header
            variant="h1"
            actions={
              <SpaceBetween direction="horizontal" size="xs">
                <Button href={session.console_url} target="_blank" variant="primary">
                  {session.bootstrap_org ? "Open AWS Access Portal" : "Open Cloud Console"}
                </Button>
                <Button onClick={onCheck}>Check</Button>
                {isPersistent ? (
                  <>
                    <Button loading={pausing} disabled={destroying} onClick={() => void handlePause()}>
                      Pause Sandbox
                    </Button>
                    <Button disabled={pausing || destroying} onClick={() => setDestroyOpen(true)}>
                      Destroy Sandbox
                    </Button>
                  </>
                ) : (
                  <Button onClick={onStop}>Stop Session</Button>
                )}
              </SpaceBetween>
            }
          >
            {title}
          </Header>
        }
      >
        <SpaceBetween size="m">
          {(scenario || isPersistent || session.bootstrap_org) && (
            <SpaceBetween direction="horizontal" size="xs">
              {session.bootstrap_org && <Badge color="blue">AWS Access Portal</Badge>}
              {isPersistent && <Badge color="green">Persistent</Badge>}
              {isPersistent && session.name && <Badge color="blue">{session.name}</Badge>}
              {scenario && (
                <>
                  <Badge color="blue">{scenario.domain}</Badge>
                  <Badge color="grey">{scenario.difficulty}</Badge>
                  {(scenario.cert_tracks ?? []).map((t) => (
                    <Badge key={t}>{t}</Badge>
                  ))}
                  <Badge color="grey">{scenario.estimated_minutes ?? 15} min</Badge>
                </>
              )}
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
      {isPersistent && (
        <>
          <SnapshotsPanel sessionId={session.id} />

          {destroyOpen && (
            <Modal
              visible
              onDismiss={() => {
                if (destroying) return;
                setDestroyOpen(false);
              }}
              header="Destroy Persistent Sandbox"
              footer={
                <Box float="right">
                  <SpaceBetween direction="horizontal" size="xs">
                    <Button variant="link" disabled={destroying} onClick={() => setDestroyOpen(false)}>
                      Cancel
                    </Button>
                    <Button
                      variant="primary"
                      loading={destroying}
                      onClick={() => void handleConfirmDestroy()}
                    >
                      Destroy Sandbox
                    </Button>
                  </SpaceBetween>
                </Box>
              }
            >
              Permanently destroy sandbox <strong>{session.name || session.id}</strong>, including its Docker
              resources, control-plane state, and all saved snapshots? This cannot be undone.
            </Modal>
          )}
        </>
      )}
    </SpaceBetween>
  );
}
