import { useEffect, useState } from "react";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Checkbox from "@cloudscape-design/components/checkbox";
import Container from "@cloudscape-design/components/container";
import Header from "@cloudscape-design/components/header";
import SpaceBetween from "@cloudscape-design/components/space-between";
import {
  fetchHint,
  getCurrentSession,
  listScenarios,
  runCheck,
  startSession,
  stopSession,
  type CheckResult,
  type ScenarioSummary,
  type Session,
} from "./api";
import { ScenarioCard } from "./components/ScenarioCard";
import { ActiveSessionView } from "./components/ActiveSessionView";
import { BootLogStream } from "./components/BootLogStream";

export default function App() {
  const [scenarios, setScenarios] = useState<ScenarioSummary[]>([]);
  const [session, setSession] = useState<Session | null>(null);
  const [activeScenario, setActiveScenario] = useState<ScenarioSummary | undefined>();
  const [cliEnv, setCliEnv] = useState("");
  const [airGapped, setAirGapped] = useState(false);
  const [launching, setLaunching] = useState(false);
  const [events, setEvents] = useState<{ step: string; message: string }[]>([]);
  const [results, setResults] = useState<CheckResult[]>([]);
  const [allPassed, setAllPassed] = useState<boolean | null>(null);

  useEffect(() => {
    listScenarios().then(setScenarios).catch(() => {});
    getCurrentSession()
      .then((d) => {
        if (d.session) {
          setSession(d.session);
          setActiveScenario(d.scenario);
          setCliEnv(d.cli_env ?? "");
        }
      })
      .catch(() => {});

    const es = new EventSource("/api/arena/sessions/events");
    es.onmessage = (ev) => {
      try {
        const parsed = JSON.parse(ev.data);
        setEvents((prev) => [...prev.slice(-20), parsed]);
      } catch {
        // ignore malformed SSE lines
      }
    };
    return () => es.close();
  }, []);

  const handleStart = async (scenarioId: string) => {
    setLaunching(true);
    setResults([]);
    setAllPassed(null);
    try {
      const data = await startSession(scenarioId, airGapped, true);
      setSession(data.session);
      setCliEnv(data.cli_env ?? "");
      setActiveScenario(scenarios.find((s) => s.id === scenarioId));
    } finally {
      setLaunching(false);
    }
  };

  const handleStop = async () => {
    await stopSession();
    setSession(null);
    setActiveScenario(undefined);
    setResults([]);
    setAllPassed(null);
  };

  const handleCheck = async () => {
    const res = await runCheck();
    setResults(res.results ?? []);
    setAllPassed(Boolean(res.all_passed));
  };

  const handleRevealHint = async (idx: number) => {
    const res = await fetchHint(idx);
    return res.hint ?? "";
  };

  return (
    <Box padding="xl">
      <SpaceBetween size="l">
        <Header
          variant="h1"
          description="Independent local cloud arena — services first, deterministic checks, zero cloud bills"
        >
          AWS Arena Portal
        </Header>

        {session ? (
          <ActiveSessionView
            session={session}
            scenario={activeScenario}
            cliEnv={cliEnv}
            results={results}
            allPassed={allPassed}
            onCheck={handleCheck}
            onStop={handleStop}
            onRevealHint={handleRevealHint}
          />
        ) : (
          <SpaceBetween size="m">
            <Container
              header={
                <Header
                  variant="h2"
                  actions={
                    <Button loading={launching} onClick={() => handleStart("")}>
                      Launch Free Sandbox
                    </Button>
                  }
                >
                  Free Sandbox
                </Header>
              }
            >
              <Checkbox checked={airGapped} onChange={({ detail }) => setAirGapped(detail.checked)}>
                Air-gapped mode (detach real internet egress bridge)
              </Checkbox>
            </Container>
            {scenarios.map((sc) => (
              <ScenarioCard key={sc.id} scenario={sc} launching={launching} onStart={handleStart} />
            ))}
          </SpaceBetween>
        )}

        <BootLogStream events={events} />
      </SpaceBetween>
    </Box>
  );
}
