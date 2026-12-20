import { useEffect, useMemo, useState } from "react";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Checkbox from "@cloudscape-design/components/checkbox";
import Container from "@cloudscape-design/components/container";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Tabs from "@cloudscape-design/components/tabs";
import {
  deleteCustomScenario,
  fetchHint,
  getCurrentSession,
  listScenariosWithProgress,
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
import { AIStudioPanel } from "./components/AIStudioPanel";
import { StudyGuidesPanel } from "./components/StudyGuidesPanel";
import { ExamSimulatorPanel } from "./components/ExamSimulatorPanel";
import { ScenarioPacksPanel } from "./components/ScenarioPacksPanel";

const CERT_TRACKS = ["All", "SAA-C03", "SOA-C02", "DVA-C02", "SAP-C02", "SCS-C02", "ANS-C01"];

export default function App() {
  const [scenarios, setScenarios] = useState<ScenarioSummary[]>([]);
  const [solvedIds, setSolvedIds] = useState<string[]>([]);
  const [session, setSession] = useState<Session | null>(null);
  const [activeScenario, setActiveScenario] = useState<ScenarioSummary | undefined>();
  const [cliEnv, setCliEnv] = useState("");
  const [airGapped, setAirGapped] = useState(false);
  const [launching, setLaunching] = useState(false);
  const [errMsg, setErrMsg] = useState<string | null>(null);
  const [events, setEvents] = useState<{ step: string; message: string }[]>([]);
  const [results, setResults] = useState<CheckResult[]>([]);
  const [allPassed, setAllPassed] = useState<boolean | null>(null);

  const [activeTab, setActiveTab] = useState("bank");
  const [search, setSearch] = useState("");
  const [selectedTrack, setSelectedTrack] = useState("All");
  const [domainFilter, setDomainFilter] = useState("All");
  const [diffFilter, setDiffFilter] = useState("All");
  const [statusFilter, setStatusFilter] = useState("All");

  const reloadScenarios = async (silent = false): Promise<ScenarioSummary[]> => {
    try {
      const data = await listScenariosWithProgress();
      setScenarios(data.scenarios);
      setSolvedIds(data.solved_ids);
      return data.scenarios;
    } catch (e) {
      if (!silent) {
        setErrMsg(`Failed to load scenarios: ${String(e)}`);
      }
      return scenarios;
    }
  };

  useEffect(() => {
    void reloadScenarios();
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

  const solvedSet = useMemo(() => new Set(solvedIds), [solvedIds]);
  const domains = useMemo(
    () => ["All", ...Array.from(new Set(scenarios.map((s) => s.domain))).sort()],
    [scenarios],
  );

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return scenarios.filter((sc) => {
      if (selectedTrack !== "All" && !(sc.cert_tracks ?? []).includes(selectedTrack)) return false;
      if (domainFilter !== "All" && sc.domain !== domainFilter) return false;
      if (diffFilter !== "All" && sc.difficulty !== diffFilter) return false;
      if (statusFilter === "Solved" && !solvedSet.has(sc.id)) return false;
      if (statusFilter === "Unsolved" && solvedSet.has(sc.id)) return false;
      if (q) {
        const hay = `${sc.id} ${sc.title} ${sc.summary} ${sc.domain} ${(sc.cert_tracks ?? []).join(" ")} ${(sc.services ?? []).join(" ")}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [scenarios, search, selectedTrack, domainFilter, diffFilter, statusFilter, solvedSet]);

  const handleStart = async (scenarioId: string): Promise<boolean> => {
    setLaunching(true);
    setErrMsg(null);
    setResults([]);
    setAllPassed(null);
    try {
      const data = await startSession(scenarioId, airGapped, true);
      setSession(data.session);
      setCliEnv(data.cli_env ?? "");
      let found = scenarios.find((s) => s.id === scenarioId);
      if (!found && scenarioId) {
        const refreshed = await reloadScenarios(true);
        found = refreshed.find((s) => s.id === scenarioId);
      }
      setActiveScenario(found);
      return true;
    } catch (e) {
      setErrMsg(String(e));
      return false;
    } finally {
      setLaunching(false);
    }
  };

  const handleStop = async () => {
    setErrMsg(null);
    try {
      await stopSession();
      setSession(null);
      setActiveScenario(undefined);
      setResults([]);
      setAllPassed(null);
      await reloadScenarios();
    } catch (e) {
      setErrMsg(String(e));
    }
  };

  const handleCheck = async () => {
    setErrMsg(null);
    try {
      const res = await runCheck();
      setResults(res.results ?? []);
      setAllPassed(Boolean(res.all_passed));
      if (res.all_passed) {
        await reloadScenarios();
      }
    } catch (e) {
      setErrMsg(String(e));
    }
  };

  const handleRevealHint = async (idx: number) => {
    const res = await fetchHint(idx);
    return res.hint ?? "";
  };

  const handleDeleteCustom = async (id: string) => {
    setErrMsg(null);
    try {
      await deleteCustomScenario(id);
      await reloadScenarios();
    } catch (e) {
      setErrMsg(String(e));
    }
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

        {errMsg && <Alert type="error" dismissible onDismiss={() => setErrMsg(null)}>{errMsg}</Alert>}

        {session ? (
          <ActiveSessionView
            key={session.id}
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
          <Tabs
            activeTabId={activeTab}
            onChange={({ detail }) => setActiveTab(detail.activeTabId)}
            tabs={[
              {
                id: "bank",
                label: `Scenario Bank (${scenarios.length})`,
                content: (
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

                    <Container
                      header={
                        <Header
                          variant="h2"
                          counter={`(${filtered.length}/${scenarios.length})`}
                          description={`Progress: ${solvedIds.length} solved`}
                        >
                          Filter Scenarios
                        </Header>
                      }
                    >
                      <SpaceBetween size="s">
                        <SpaceBetween direction="horizontal" size="xs">
                          {CERT_TRACKS.map((track) => (
                            <Button
                              key={track}
                              variant={selectedTrack === track ? "primary" : "normal"}
                              onClick={() => setSelectedTrack(track)}
                            >
                              {track}
                            </Button>
                          ))}
                        </SpaceBetween>
                        <SpaceBetween direction="horizontal" size="s">
                          <Input
                            value={search}
                            onChange={({ detail }) => setSearch(detail.value)}
                            placeholder="Search title, service, track..."
                          />
                          <Select
                            selectedOption={{ label: domainFilter, value: domainFilter }}
                            onChange={({ detail }) => setDomainFilter(detail.selectedOption.value || "All")}
                            options={domains.map((d) => ({ label: d, value: d }))}
                            ariaLabel="Domain filter"
                          />
                          <Select
                            selectedOption={{ label: diffFilter, value: diffFilter }}
                            onChange={({ detail }) => setDiffFilter(detail.selectedOption.value || "All")}
                            options={["All", "easy", "medium", "hard"].map((d) => ({ label: d, value: d }))}
                            ariaLabel="Difficulty filter"
                          />
                          <Select
                            selectedOption={{ label: statusFilter, value: statusFilter }}
                            onChange={({ detail }) => setStatusFilter(detail.selectedOption.value || "All")}
                            options={["All", "Solved", "Unsolved"].map((s) => ({ label: s, value: s }))}
                            ariaLabel="Status filter"
                          />
                        </SpaceBetween>
                      </SpaceBetween>
                    </Container>

                    {filtered.length === 0 ? (
                      <Box textAlign="center" color="text-body-secondary">
                        No scenarios match the current filters.
                      </Box>
                    ) : (
                      filtered.map((sc) => (
                        <ScenarioCard
                          key={sc.id}
                          scenario={sc}
                          solved={solvedSet.has(sc.id)}
                          launching={launching}
                          onStart={handleStart}
                          onDelete={handleDeleteCustom}
                        />
                      ))
                    )}
                  </SpaceBetween>
                ),
              },
              {
                id: "studio",
                label: "AI Scenario Studio",
                content: (
                  <AIStudioPanel
                    onSaved={async () => {
                      await reloadScenarios();
                    }}
                    onLaunch={async (id) => {
                      setActiveTab("bank");
                      await handleStart(id);
                    }}
                  />
                ),
              },
              {
                id: "study",
                label: "Study Guides & FSRS",
                content: (
                  <StudyGuidesPanel
                    onLaunchScenario={async (id) => {
                      if (await handleStart(id)) setActiveTab("bank");
                    }}
                  />
                ),
              },
              {
                id: "exams",
                label: "Exam Simulator",
                content: (
                  <ExamSimulatorPanel
                    onLaunchScenario={async (id) => {
                      if (await handleStart(id)) setActiveTab("bank");
                    }}
                  />
                ),
              },
              {
                id: "packs",
                label: "Import / Export Packs",
                content: (
                  <ScenarioPacksPanel
                    onImported={async () => {
                      await reloadScenarios();
                    }}
                  />
                ),
              },
            ]}
          />
        )}

        <BootLogStream events={events} />
      </SpaceBetween>
    </Box>
  );
}
