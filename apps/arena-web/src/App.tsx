import { useEffect, useMemo, useState } from "react";
import Alert from "@cloudscape-design/components/alert";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Checkbox from "@cloudscape-design/components/checkbox";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import ProgressBar from "@cloudscape-design/components/progress-bar";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import {
  deleteCustomScenario,
  destroySession,
  fetchHint,
  getCurrentSession,
  listPersistentSessions,
  listScenariosWithProgress,
  pauseCurrentSession,
  resumeSession,
  runCheck,
  startSession,
  stopSession,
  type CheckResult,
  type PersistentSessionSummary,
  type ScenarioSummary,
  type Session,
} from "./api";
import { ScenarioCard } from "./components/ScenarioCard";
import { ActiveSessionView } from "./components/ActiveSessionView";
import { BootLogStream } from "./components/BootLogStream";
import { StudyGuidesPanel } from "./components/StudyGuidesPanel";
import { ExamSimulatorPanel } from "./components/ExamSimulatorPanel";
import { ScenarioPacksPanel } from "./components/ScenarioPacksPanel";

interface CertMeta {
  code: string;
  title: string;
  level: string;
  focus: string;
}

const CERT_METADATA: CertMeta[] = [
  { code: "SAA-C03", title: "Solutions Architect – Associate", level: "Associate", focus: "VPC networking, storage tiers, high availability, decoupling, and cost optimization." },
  { code: "SOA-C03", title: "CloudOps Engineer – Associate", level: "Associate", focus: "CloudWatch observability, SSM operations, CloudFormation, backups, and patching." },
  { code: "DVA-C03", title: "Developer – Associate", level: "Associate", focus: "Lambda, API Gateway, DynamoDB, Step Functions, X-Ray, and CI/CD pipelines." },
  { code: "SAP-C03", title: "Solutions Architect – Professional", level: "Professional", focus: "Multi-account Organizations, Control Tower, TGW, hybrid migration, and enterprise DR." },
  { code: "SCS-C03", title: "Security – Specialty", level: "Specialty", focus: "IAM/SCP boundaries, KMS encryption, CloudTrail, GuardDuty, Config, and WAFv2." },
  { code: "ANS-C01", title: "Advanced Networking – Specialty (Retiring Dec 2026)", level: "Specialty", focus: "Transit Gateway, peering, NACLs/SGs, PrivateLink, Route 53 DNS, and edge security." },
];

const CERT_TRACKS = ["All", ...CERT_METADATA.map((c) => c.code)];

export default function App() {
  const [scenarios, setScenarios] = useState<ScenarioSummary[]>([]);
  const [solvedIds, setSolvedIds] = useState<string[]>([]);
  const [savedSandboxes, setSavedSandboxes] = useState<PersistentSessionSummary[]>([]);
  const [loadingSaved, setLoadingSaved] = useState(false);
  const [resumingId, setResumingId] = useState<string | null>(null);
  const [pausing, setPausing] = useState(false);
  const [pendingDeleteSandbox, setPendingDeleteSandbox] = useState<PersistentSessionSummary | null>(null);
  const [deletingSandboxId, setDeletingSandboxId] = useState<string | null>(null);
  const sandboxBusy = resumingId !== null || deletingSandboxId !== null || pausing;

  const [session, setSession] = useState<Session | null>(null);
  const [sessionWarnings, setSessionWarnings] = useState<string[]>([]);
  const [activeScenario, setActiveScenario] = useState<ScenarioSummary | undefined>();
  const [cliEnv, setCliEnv] = useState("");
  const [airGapped, setAirGapped] = useState(false);
  const [persistent, setPersistent] = useState(false);
  const [bootstrapOrg, setBootstrapOrg] = useState(true);
  const [sandboxName, setSandboxName] = useState("");
  const [launching, setLaunching] = useState(false);
  const [errMsg, setErrMsg] = useState<string | null>(null);
  const [events, setEvents] = useState<{ step: string; message: string }[]>([]);
  const [results, setResults] = useState<CheckResult[]>([]);
  const [allPassed, setAllPassed] = useState<boolean | null>(null);

  const [activeTab, setActiveTab] = useState("bank");
  const [search, setSearch] = useState("");
  const [selectedTrack, setSelectedTrack] = useState<string | null>(null);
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

  const reloadSavedSandboxes = async () => {
    setLoadingSaved(true);
    try {
      const list = await listPersistentSessions();
      setSavedSandboxes(list);
    } catch (e) {
      setErrMsg(`Failed to load saved sandboxes: ${String(e)}`);
    } finally {
      setLoadingSaved(false);
    }
  };

  useEffect(() => {
    void reloadScenarios();
    void reloadSavedSandboxes();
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

  const trackStats = useMemo(() => {
    const map: Record<string, { total: number; solved: number }> = {};
    for (const meta of CERT_METADATA) {
      map[meta.code] = { total: 0, solved: 0 };
    }
    for (const sc of scenarios) {
      const isSolved = solvedSet.has(sc.id);
      for (const tr of sc.cert_tracks ?? []) {
        if (!map[tr]) continue;
        map[tr].total++;
        if (isSolved) map[tr].solved++;
      }
    }
    return map;
  }, [scenarios, solvedSet]);

  const filtered = useMemo(() => {
    if (selectedTrack === null) return [];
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

  const handleStart = async (
    scenarioId: string,
    opts?: { persistent?: boolean; name?: string; bootstrap_org?: boolean },
  ): Promise<boolean> => {
    setLaunching(true);
    setErrMsg(null);
    setResults([]);
    setAllPassed(null);
    setSessionWarnings([]);
    try {
      const data = await startSession(scenarioId, airGapped, true, opts);
      setSession(data.session);
      setCliEnv(data.cli_env ?? "");
      let found = scenarios.find((s) => s.id === scenarioId);
      if (!found && scenarioId) {
        const refreshed = await reloadScenarios(true);
        found = refreshed.find((s) => s.id === scenarioId);
      }
      setActiveScenario(found);
      if (opts?.persistent) {
        setSandboxName("");
      }
      await reloadSavedSandboxes();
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
      setSessionWarnings([]);
      setActiveScenario(undefined);
      setResults([]);
      setAllPassed(null);
      await Promise.all([reloadScenarios(), reloadSavedSandboxes()]);
    } catch (e) {
      setErrMsg(String(e));
    }
  };

  const handlePause = async () => {
    if (sandboxBusy) return;
    setPausing(true);
    setErrMsg(null);
    try {
      await pauseCurrentSession();
      setSession(null);
      setSessionWarnings([]);
      setActiveScenario(undefined);
      setResults([]);
      setAllPassed(null);
      await Promise.all([reloadScenarios(), reloadSavedSandboxes()]);
    } catch (e) {
      setErrMsg(String(e));
    } finally {
      setPausing(false);
    }
  };

  const handleResume = async (id: string) => {
    if (sandboxBusy) return;
    setResumingId(id);
    setErrMsg(null);
    setResults([]);
    setAllPassed(null);
    try {
      const res = await resumeSession(id, true);
      setSession(res.session);
      setCliEnv(res.cli_env ?? "");
      setSessionWarnings(res.warnings ?? []);
      const scId = res.session.scenario_id;
      let found = scId ? scenarios.find((s) => s.id === scId) : undefined;
      if (!found && scId) {
        const refreshed = await reloadScenarios(true);
        found = refreshed.find((s) => s.id === scId);
      }
      setActiveScenario(found);
      await reloadSavedSandboxes();
    } catch (e) {
      setErrMsg(String(e));
    } finally {
      setResumingId(null);
    }
  };

  const handleDestroy = async (id: string) => {
    setErrMsg(null);
    try {
      await destroySession(id);
      if (session?.id === id) {
        setSession(null);
        setSessionWarnings([]);
        setActiveScenario(undefined);
        setResults([]);
        setAllPassed(null);
      }
      await Promise.all([reloadScenarios(), reloadSavedSandboxes()]);
    } catch (e) {
      setErrMsg(String(e));
    }
  };

  const handleConfirmDeleteSandbox = async () => {
    if (!pendingDeleteSandbox || sandboxBusy) return;
    setDeletingSandboxId(pendingDeleteSandbox.id);
    try {
      await handleDestroy(pendingDeleteSandbox.id);
    } finally {
      setDeletingSandboxId(null);
      setPendingDeleteSandbox(null);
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
            warnings={sessionWarnings}
            onCheck={handleCheck}
            onStop={handleStop}
            onPause={handlePause}
            onDestroy={handleDestroy}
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
                            <Button
                              loading={launching}
                              disabled={launching || sandboxBusy}
                              onClick={() =>
                                void handleStart("", {
                                  persistent,
                                  name: persistent ? sandboxName : undefined,
                                  bootstrap_org: bootstrapOrg,
                                })
                              }
                            >
                              Launch Free Sandbox
                            </Button>
                          }
                        >
                          Free Sandbox
                        </Header>
                      }
                    >
                      <SpaceBetween size="s">
                        <Checkbox checked={airGapped} onChange={({ detail }) => setAirGapped(detail.checked)}>
                          Air-gapped mode (detach real internet egress bridge)
                        </Checkbox>
                        <Checkbox checked={persistent} onChange={({ detail }) => setPersistent(detail.checked)}>
                          Persistent sandbox (pause/resume &amp; control-plane snapshots)
                        </Checkbox>
                        <Checkbox checked={bootstrapOrg} onChange={({ detail }) => setBootstrapOrg(detail.checked)}>
                          Initialize AWS Organization &amp; Access Portal
                        </Checkbox>
                        {persistent && (
                          <FormField label="Sandbox name (optional)">
                            <Input
                              value={sandboxName}
                              onChange={({ detail }) => setSandboxName(detail.value)}
                              placeholder="e.g. multi-vpc-lab"
                            />
                          </FormField>
                        )}
                      </SpaceBetween>
                    </Container>

                    <Container
                      header={
                        <Header
                          variant="h2"
                          counter={`(${savedSandboxes.length})`}
                          actions={
                            <Button loading={loadingSaved} onClick={() => void reloadSavedSandboxes()}>
                              Refresh
                            </Button>
                          }
                        >
                          Saved Sandboxes
                        </Header>
                      }
                    >
                      <Table
                        items={savedSandboxes}
                        trackBy="id"
                        empty={
                          <Box textAlign="center" color="text-body-secondary">
                            No saved persistent sandboxes yet. Check &ldquo;Persistent sandbox&rdquo; above when launching a Free Sandbox.
                          </Box>
                        }
                        columnDefinitions={[
                          {
                            id: "name",
                            header: "Sandbox",
                            cell: (item) => (
                              <SpaceBetween size="xxxs">
                                <Box fontWeight="bold">{item.name || item.id}</Box>
                                {item.name && (
                                  <Box variant="small" color="text-body-secondary">
                                    {item.id}
                                  </Box>
                                )}
                              </SpaceBetween>
                            ),
                          },
                          {
                            id: "status",
                            header: "Status",
                            cell: (item) =>
                              item.status === "paused" ? (
                                <Badge color="grey">Paused</Badge>
                              ) : item.status === "ready" ? (
                                <Badge color="green">Ready</Badge>
                              ) : (
                                <Badge>{item.status}</Badge>
                              ),
                          },
                          {
                            id: "regions",
                            header: "Regions",
                            cell: (item) => (item.regions ?? []).join(", ") || "—",
                          },
                          {
                            id: "snapshots",
                            header: "Snapshots",
                            cell: (item) => String(item.snapshot_count ?? 0),
                          },
                          {
                            id: "actions",
                            header: "Actions",
                            cell: (item) => (
                              <SpaceBetween direction="horizontal" size="xs">
                                {item.status === "paused" && (
                                  <Button
                                    variant="primary"
                                    loading={resumingId === item.id}
                                    disabled={launching || (sandboxBusy && resumingId !== item.id)}
                                    onClick={() => void handleResume(item.id)}
                                  >
                                    Resume
                                  </Button>
                                )}
                                <Button
                                  disabled={launching || sandboxBusy}
                                  onClick={() => setPendingDeleteSandbox(item)}
                                >
                                  Delete
                                </Button>
                              </SpaceBetween>
                            ),
                          },
                        ]}
                      />
                    </Container>

                    {selectedTrack === null ? (
                      <Container
                        header={
                          <Header
                            variant="h2"
                            counter={`(${scenarios.length} labs)`}
                            description="Choose a certification track to focus on its curated hands-on troubleshooting labs."
                            actions={
                              <Button onClick={() => setSelectedTrack("All")}>
                                Browse All Labs
                              </Button>
                            }
                          >
                            Select a Certification Track
                          </Header>
                        }
                      >
                        <ColumnLayout columns={3}>
                          {CERT_METADATA.map((meta) => {
                            const st = trackStats[meta.code] ?? { total: 0, solved: 0 };
                            const pct = st.total > 0 ? Math.round((st.solved / st.total) * 100) : 0;
                            return (
                              <Container
                                key={meta.code}
                                header={
                                  <Header
                                    variant="h3"
                                    actions={
                                      <Badge color={meta.level === "Professional" ? "red" : meta.level === "Specialty" ? "blue" : "green"}>
                                        {meta.level}
                                      </Badge>
                                    }
                                  >
                                    {meta.code}
                                  </Header>
                                }
                              >
                                <SpaceBetween size="s">
                                  <Box fontWeight="bold">{meta.title}</Box>
                                  <Box variant="small" color="text-body-secondary">
                                    {meta.focus}
                                  </Box>
                                  <ProgressBar
                                    value={pct}
                                    additionalInfo={`${st.solved} / ${st.total} solved`}
                                    description={`${st.total} hands-on labs`}
                                  />
                                  <Button
                                    variant="primary"
                                    onClick={() => {
                                      setSelectedTrack(meta.code);
                                      setDomainFilter("All");
                                      setDiffFilter("All");
                                      setStatusFilter("All");
                                      setSearch("");
                                    }}
                                  >
                                    Select {meta.code}
                                  </Button>
                                </SpaceBetween>
                              </Container>
                            );
                          })}
                        </ColumnLayout>
                      </Container>
                    ) : (
                      <>
                        <Container
                          header={
                            <Header
                              variant="h2"
                              counter={`(${filtered.length}/${scenarios.length})`}
                              description={`Track: ${selectedTrack === "All" ? "All Certifications" : selectedTrack} · Progress: ${solvedIds.length} solved`}
                              actions={
                                <Button onClick={() => setSelectedTrack(null)}>
                                  All Certifications
                                </Button>
                              }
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
                      </>
                    )}
                  </SpaceBetween>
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

        {pendingDeleteSandbox !== null && (
          <Modal
            visible
            onDismiss={() => {
              if (deletingSandboxId !== null) return;
              setPendingDeleteSandbox(null);
            }}
            header="Delete Saved Sandbox"
            footer={
              <Box float="right">
                <SpaceBetween direction="horizontal" size="xs">
                  <Button
                    variant="link"
                    disabled={deletingSandboxId !== null}
                    onClick={() => setPendingDeleteSandbox(null)}
                  >
                    Cancel
                  </Button>
                  <Button
                    variant="primary"
                    loading={deletingSandboxId !== null}
                    disabled={resumingId !== null || pausing}
                    onClick={() => void handleConfirmDeleteSandbox()}
                  >
                    Delete Sandbox
                  </Button>
                </SpaceBetween>
              </Box>
            }
          >
            Permanently delete sandbox{" "}
            <strong>{pendingDeleteSandbox.name || pendingDeleteSandbox.id}</strong>, including its
            Docker resources, control-plane state, and all saved snapshots? This cannot be undone.
          </Modal>
        )}

        <BootLogStream events={events} />
      </SpaceBetween>
    </Box>
  );
}
