import { useEffect, useRef, useState } from "react";
import Alert from "@cloudscape-design/components/alert";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
import ExpandableSection from "@cloudscape-design/components/expandable-section";
import Header from "@cloudscape-design/components/header";
import ProgressBar from "@cloudscape-design/components/progress-bar";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import {
  fetchStudyGuides,
  fetchStudyQueue,
  resetStudyProgress,
  submitFSRSReview,
  type QueueItem,
  type StudyStats,
  type TrackGuide,
} from "../api";

const TRACKS = ["All", "SAA-C03", "SOA-C02", "DVA-C02", "SAP-C02", "SCS-C02", "ANS-C01"];

interface StudyGuidesPanelProps {
  onLaunchScenario: (scenarioId: string) => void;
  onStatsUpdated?: (stats: StudyStats) => void;
}

export function StudyGuidesPanel({ onLaunchScenario, onStatsUpdated }: StudyGuidesPanelProps) {
  const [selectedTrack, setSelectedTrack] = useState("All");
  const [subTab, setSubTab] = useState("review");
  const [guides, setGuides] = useState<TrackGuide[]>([]);
  const [queue, setQueue] = useState<QueueItem[]>([]);
  const [stats, setStats] = useState<StudyStats | null>(null);
  const [showBack, setShowBack] = useState(false);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [errMsg, setErrMsg] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const reqGenRef = useRef(0);

  const loadData = async (track: string) => {
    const gen = ++reqGenRef.current;
    setLoading(true);
    setShowBack(false);
    setErrMsg(null);
    try {
      const [g, q] = await Promise.all([fetchStudyGuides(track), fetchStudyQueue(track, 72)]);
      if (gen !== reqGenRef.current) return;
      setGuides(g);
      setQueue(q.items ?? []);
      setStats(q.stats ?? null);
      if (q.stats && onStatsUpdated) onStatsUpdated(q.stats);
    } catch (e) {
      if (gen !== reqGenRef.current) return;
      setErrMsg(`Failed to load study data: ${String(e)}`);
    } finally {
      if (gen === reqGenRef.current) setLoading(false);
    }
  };

  useEffect(() => {
    void loadData(selectedTrack);
  }, [selectedTrack]);

  const activeItem = queue[0];

  const handleRate = async (rating: 1 | 2 | 3 | 4) => {
    if (!activeItem || busy) return;
    const gen = ++reqGenRef.current;
    setBusy(true);
    setErrMsg(null);
    setNotice(null);
    try {
      const resp = await submitFSRSReview(activeItem.card.id, rating);
      if (gen !== reqGenRef.current) return;
      setNotice(`Scheduled "${activeItem.card.id}" in ${resp.interval_label} (state: ${resp.card.state}, reps: ${resp.card.reps}).`);
      const q = await fetchStudyQueue(selectedTrack, 72);
      if (gen !== reqGenRef.current) return;
      setQueue(q.items ?? []);
      setStats(q.stats ?? null);
      setShowBack(false);
      if (q.stats && onStatsUpdated) onStatsUpdated(q.stats);
    } catch (e) {
      if (gen !== reqGenRef.current) return;
      setErrMsg(`Failed to save review: ${String(e)}`);
    } finally {
      setBusy(false);
    }
  };

  const handleReset = async () => {
    setBusy(true);
    setErrMsg(null);
    try {
      await resetStudyProgress(selectedTrack);
      setNotice(`Reset FSRS progress for ${selectedTrack === "All" ? "all tracks" : selectedTrack}.`);
      await loadData(selectedTrack);
    } catch (e) {
      setErrMsg(`Failed to reset progress: ${String(e)}`);
    } finally {
      setBusy(false);
    }
  };

  return (
    <SpaceBetween size="m">
      {errMsg && <Alert type="error" dismissible onDismiss={() => setErrMsg(null)}>{errMsg}</Alert>}
      {notice && <Alert type="success" dismissible onDismiss={() => setNotice(null)}>{notice}</Alert>}

      <Container
        header={
          <Header
            variant="h2"
            description="FSRS-4.5 spaced repetition flashcards and certification domain study guides persisted in SQLite"
            actions={
              <Button disabled={busy} onClick={handleReset}>
                Reset {selectedTrack} Progress
              </Button>
            }
          >
            Certification Study Hub
          </Header>
        }
      >
        <SpaceBetween size="m">
          <SpaceBetween direction="horizontal" size="xs">
            {TRACKS.map((t) => (
              <Button
                key={t}
                disabled={busy}
                variant={selectedTrack === t ? "primary" : "normal"}
                onClick={() => setSelectedTrack(t)}
              >
                {t}
              </Button>
            ))}
          </SpaceBetween>
          {stats && (
            <ColumnLayout columns={4} variant="text-grid">
              <div>
                <Box variant="awsui-key-label">Due Now</Box>
                <Box fontSize="display-l" fontWeight="bold">{stats.due_count}</Box>
              </div>
              <div>
                <Box variant="awsui-key-label">Reviewed Today</Box>
                <Box fontSize="display-l" fontWeight="bold">{stats.reviewed_today}</Box>
              </div>
              <div>
                <Box variant="awsui-key-label">Total Cards</Box>
                <Box fontSize="display-l" fontWeight="bold">{stats.total_cards}</Box>
              </div>
              <div>
                <ProgressBar
                  value={stats.mastery_percent}
                  label="Mastery"
                  description={`New ${stats.new_count} · Learning ${stats.learning_count} · Relearning ${stats.relearning_count} · Review ${stats.review_count}`}
                />
              </div>
            </ColumnLayout>
          )}
        </SpaceBetween>
      </Container>

      <Tabs
        activeTabId={subTab}
        onChange={({ detail }) => setSubTab(detail.activeTabId)}
        tabs={[
          {
            id: "review",
            label: `Daily FSRS Queue (${queue.length} due)`,
            content: loading ? (
              <Container>
                <Box textAlign="center" padding="l" color="text-body-secondary">
                  Loading flashcards...
                </Box>
              </Container>
            ) : activeItem ? (
              <Container
                header={
                  <Header
                    variant="h2"
                    actions={
                      activeItem.card.related_scenario_id ? (
                        <Button onClick={() => onLaunchScenario(activeItem.card.related_scenario_id!)}>
                          Practice Related Lab
                        </Button>
                      ) : undefined
                    }
                  >
                    <SpaceBetween direction="horizontal" size="xs">
                      <Badge color="blue">{activeItem.card.track}</Badge>
                      <Badge color="grey">{activeItem.card.domain}</Badge>
                      <Badge>{activeItem.state.state}</Badge>
                    </SpaceBetween>
                  </Header>
                }
              >
                <SpaceBetween size="l">
                  <Box fontSize="heading-m" padding={{ vertical: "s" }}>
                    {activeItem.card.front}
                  </Box>

                  {!showBack ? (
                    <Button variant="primary" onClick={() => setShowBack(true)}>
                      Show Answer
                    </Button>
                  ) : (
                    <SpaceBetween size="m">
                      <Alert type="info" header="Answer">
                        {activeItem.card.back}
                      </Alert>
                      <Box variant="awsui-key-label">How well did you recall this? (FSRS-4.5)</Box>
                      <SpaceBetween direction="horizontal" size="s">
                        <Button disabled={busy} onClick={() => handleRate(1)}>
                          Again ({activeItem.interval_previews["1"] ?? "1m"})
                        </Button>
                        <Button disabled={busy} onClick={() => handleRate(2)}>
                          Hard ({activeItem.interval_previews["2"] ?? "5m"})
                        </Button>
                        <Button variant="primary" disabled={busy} onClick={() => handleRate(3)}>
                          Good ({activeItem.interval_previews["3"] ?? "1d"})
                        </Button>
                        <Button disabled={busy} onClick={() => handleRate(4)}>
                          Easy ({activeItem.interval_previews["4"] ?? "4d"})
                        </Button>
                      </SpaceBetween>
                    </SpaceBetween>
                  )}
                </SpaceBetween>
              </Container>
            ) : (
              <Container>
                <Box textAlign="center" padding="l">
                  <SpaceBetween size="s">
                    <Box variant="h3">All caught up for {selectedTrack}!</Box>
                    <Box color="text-body-secondary">
                      No flashcards are currently due. Switch tracks or reset progress to practice again.
                    </Box>
                  </SpaceBetween>
                </Box>
              </Container>
            ),
          },
          {
            id: "guides",
            label: `Study Guides (${guides.length})`,
            content: (
              <SpaceBetween size="m">
                {guides.map((g) => (
                  <Container
                    key={g.code}
                    header={
                      <Header
                        variant="h2"
                        description={g.overview}
                        actions={
                          <SpaceBetween direction="horizontal" size="xs">
                            <Badge color="blue">{g.level}</Badge>
                            <Badge color="green">Pass: {g.passing_score}/1000 ({g.passing_percent}%)</Badge>
                            <Badge color="grey">{g.exam_minutes} min</Badge>
                          </SpaceBetween>
                        }
                      >
                        {g.code} — {g.title}
                      </Header>
                    }
                  >
                    <SpaceBetween size="s">
                      {g.chapters.map((ch, idx) => (
                        <ExpandableSection
                          key={ch.id}
                          defaultExpanded={idx === 0}
                          headerText={`${ch.title} (${ch.weight_percent}% weight)`}
                        >
                          <SpaceBetween size="m">
                            <Box color="text-body-secondary">{ch.summary}</Box>
                            <div>
                              <Box variant="awsui-key-label">Key Exam Takeaways</Box>
                              <ul style={{ margin: "6px 0", paddingLeft: 20 }}>
                                {ch.key_concepts.map((kc, i) => (
                                  <li key={i}>{kc}</li>
                                ))}
                              </ul>
                            </div>
                            <Table
                              variant="embedded"
                              header={<Header variant="h3">Architecture Decision Table</Header>}
                              columnDefinitions={[
                                { id: "scenario", header: "Scenario", cell: (r) => r.scenario },
                                { id: "choice", header: "Recommended Choice", cell: (r) => <strong>{r.choice}</strong> },
                                { id: "why", header: "Why", cell: (r) => r.why },
                              ]}
                              items={ch.decision_table}
                            />
                            <div>
                              <Box variant="awsui-key-label">CLI Cheatsheet</Box>
                              <SpaceBetween size="xs">
                                {ch.cli_cheatsheet.map((cmd, i) => (
                                  <div
                                    key={i}
                                    style={{
                                      display: "flex",
                                      alignItems: "center",
                                      justifyContent: "space-between",
                                      gap: 8,
                                      background: "#0f1b2a",
                                      color: "#e6edf3",
                                      padding: "8px 12px",
                                      borderRadius: 4,
                                      fontFamily: "monospace",
                                      fontSize: 12,
                                    }}
                                  >
                                    <span style={{ overflowX: "auto" }}>{cmd}</span>
                                    <CopyToClipboard
                                      textToCopy={cmd}
                                      copyButtonText="Copy"
                                      copySuccessText="Copied"
                                      copyErrorText="Failed"
                                      variant="inline"
                                    />
                                  </div>
                                ))}
                              </SpaceBetween>
                            </div>
                            <div>
                              <Box variant="awsui-key-label">Hands-On Labs</Box>
                              <SpaceBetween direction="horizontal" size="xs">
                                {ch.related_scenario_ids.map((sid) => (
                                  <Button key={sid} onClick={() => onLaunchScenario(sid)}>
                                    Launch {sid}
                                  </Button>
                                ))}
                              </SpaceBetween>
                            </div>
                          </SpaceBetween>
                        </ExpandableSection>
                      ))}
                    </SpaceBetween>
                  </Container>
                ))}
              </SpaceBetween>
            ),
          },
        ]}
      />
    </SpaceBetween>
  );
}
