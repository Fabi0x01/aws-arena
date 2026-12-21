import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Link from "@cloudscape-design/components/link";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import { fetchHomeCounts, fetchHomeWidgets, type SessionInfo } from "../api";
import type { CapabilityManifest } from "../capabilities";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import { ServiceTile } from "../components/AwsTopHeader";
import { AwsInfoLink } from "../components/aws";
import {
  DEFAULT_HOME_LAYOUT,
  HomeBoardWidgets,
  HomeWidgetPalette,
  type HomeWidgetDef,
} from "../components/HomeBoardWidgets";
import { useConsole } from "../context/ConsoleContext";
import { StarSvg } from "../icons/ResourceIcons";
import { availableServices, regionDisplayName, SERVICE_CATALOG, SERVICE_CATEGORIES } from "../serviceCatalog";

export function HomePage({
  session,
  manifest,
}: {
  session: SessionInfo;
  manifest?: CapabilityManifest;
}) {
  const {
    navigate,
    recentlyVisited,
    favorites,
    toggleFavorite,
    activeRegion,
    preferences,
    updatePreferences,
  } = useConsole();
  const [svcQuery, setSvcQuery] = useState("");
  const [svcCat, setSvcCat] = useState("All");
  const [paletteOpen, setPaletteOpen] = useState(false);

  const countsQ = useQuery({
    queryKey: ["home-counts", activeRegion],
    queryFn: () => fetchHomeCounts(activeRegion),
  });
  const counts = countsQ.data;
  const { data: widgets } = useQuery({
    queryKey: ["home-widgets", activeRegion],
    queryFn: () => fetchHomeWidgets(activeRegion),
    retry: false,
  });

  const enabledCatalog = useMemo(
    () => (manifest ? availableServices(manifest) : SERVICE_CATALOG),
    [manifest],
  );

  const enabledCategories = useMemo(() => {
    const present = new Set(enabledCatalog.map((s) => s.category));
    return ["All", ...SERVICE_CATEGORIES.filter((c) => present.has(c))];
  }, [enabledCatalog]);

  const dirServices = useMemo(() => {
    const q = svcQuery.trim().toLowerCase();
    return enabledCatalog.filter((s) => {
      if (svcCat !== "All" && s.category !== svcCat) return false;
      if (!q) return true;
      return (
        s.name.toLowerCase().includes(q) ||
        s.category.toLowerCase().includes(q) ||
        s.description.toLowerCase().includes(q)
      );
    });
  }, [enabledCatalog, svcQuery, svcCat]);

  const layout = preferences.home_layout;
  const activeIds = useMemo(() => new Set(layout.map((w) => w.id)), [layout]);

  const handleToggleWidget = (widget: HomeWidgetDef, shouldAdd: boolean) => {
    if (shouldAdd) {
      if (activeIds.has(widget.id)) return;
      updatePreferences({
        home_layout: [
          ...layout,
          {
            id: widget.id,
            columnSpan: widget.defaultColumnSpan,
            rowSpan: widget.defaultRowSpan,
          },
        ],
      });
    } else {
      updatePreferences({
        home_layout: layout.filter((entry) => entry.id !== widget.id),
      });
    }
  };

  const handleResetLayout = () => {
    updatePreferences({ home_layout: DEFAULT_HOME_LAYOUT });
  };

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="home" view="overview" />}
        description={`Local AWS cloud simulator — ${regionDisplayName(activeRegion)} (${activeRegion})`}
        actions={
          <SpaceBetween direction="horizontal" size="xs">
            <Button onClick={handleResetLayout}>Reset to default layout</Button>
            <span className="aws-home-add-widgets-wrap">
              <Button
                variant="primary"
                iconName="add-plus"
                onClick={() => setPaletteOpen(true)}
              >
                Add widgets
              </Button>
            </span>
          </SpaceBetween>
        }
      >
        Console Home
      </Header>

      <AccessDeniedAlert error={countsQ.error} errors={counts?.errors} />

      <HomeBoardWidgets
        layout={layout}
        session={session}
        counts={counts}
        widgets={widgets}
        recentlyVisited={recentlyVisited}
        favorites={favorites}
        onNavigate={(service, view) => navigate(service, view)}
        onLayoutChange={(next) => updatePreferences({ home_layout: next })}
        onOpenAddWidgets={() => setPaletteOpen(true)}
      />

      <div data-testid="all-services-directory">
        <Container
          header={
            <Header
              variant="h2"
              counter={`(${dirServices.length}/${enabledCatalog.length})`}
              description="Browse all available services and pin shortcuts to the top bar"
              actions={
                <Input
                  value={svcQuery}
                  onChange={({ detail }) => setSvcQuery(detail.value)}
                  placeholder="Filter services..."
                />
              }
            >
              All services
            </Header>
          }
        >
          <div className="aws-category-pills" role="group" aria-label="Filter services by category">
            {enabledCategories.map((cat) => (
              <button
                key={cat}
                type="button"
                aria-pressed={svcCat === cat}
                className={`aws-category-pill ${svcCat === cat ? "active" : ""}`}
                onClick={() => setSvcCat(cat)}
              >
                {cat}
              </button>
            ))}
          </div>
          <div className="aws-service-dir-grid">
            {dirServices.map((s) => {
              const starred = favorites.includes(s.id);
              return (
                <div key={s.id} className="aws-service-dir-card">
                  <div style={{ display: "flex", alignItems: "center", gap: 10, minWidth: 0 }}>
                    <ServiceTile id={s.id} size="md" />
                    <div style={{ minWidth: 0 }}>
                      <div>
                        <Link
                          href={`#${s.id}/${s.defaultView}`}
                          onFollow={(e) => {
                            e.preventDefault();
                            navigate(s.id, s.defaultView);
                          }}
                        >
                          <strong>{s.shortName}</strong>
                        </Link>
                      </div>
                      <Box variant="small" color="text-body-secondary">
                        {s.category}
                      </Box>
                    </div>
                  </div>
                  <button
                    type="button"
                    className={`aws-star-btn ${starred ? "starred" : ""}`}
                    aria-label={starred ? `Remove ${s.name} from favorites` : `Add ${s.name} to favorites`}
                    onClick={() => toggleFavorite(s.id)}
                  >
                    <StarSvg filled={starred} />
                  </button>
                </div>
              );
            })}
          </div>
        </Container>
      </div>

      <Modal
        visible={paletteOpen}
        onDismiss={() => setPaletteOpen(false)}
        header="Add widgets"
        size="large"
        footer={
          <Box float="right">
            <Button variant="primary" onClick={() => setPaletteOpen(false)}>
              Done
            </Button>
          </Box>
        }
      >
        {paletteOpen ? (
          <HomeWidgetPalette activeIds={activeIds} onToggleWidget={handleToggleWidget} />
        ) : null}
      </Modal>
    </SpaceBetween>
  );
}
