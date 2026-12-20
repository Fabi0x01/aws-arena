import { useEffect, useMemo, useState } from "react";
import Box from "@cloudscape-design/components/box";
import Container from "@cloudscape-design/components/container";
import ContentLayout from "@cloudscape-design/components/content-layout";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import RadioGroup from "@cloudscape-design/components/radio-group";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Tabs from "@cloudscape-design/components/tabs";
import Toggle from "@cloudscape-design/components/toggle";
import type {
  ConsoleAccountColor,
  ConsoleFavoritesDisplay,
  ConsoleFavoritesSize,
} from "../api";
import { useConsole } from "../context/ConsoleContext";
import { regionDisplayName } from "../serviceCatalog";
import type { ConsoleDensityMode, ConsoleThemeMode } from "../theme";

interface AccountColorOption {
  value: ConsoleAccountColor;
  label: string;
  hex: string;
}

const ACCOUNT_COLOR_OPTIONS: AccountColorOption[] = [
  { value: "none", label: "None", hex: "transparent" },
  { value: "pink", label: "Pink", hex: "#e762a3" },
  { value: "purple", label: "Purple", hex: "#8c4fff" },
  { value: "dark-blue", label: "Dark blue", hex: "#0972d3" },
  { value: "light-blue", label: "Light blue", hex: "#38b2e3" },
  { value: "teal", label: "Teal", hex: "#00a1c9" },
  { value: "green", label: "Green", hex: "#1d8102" },
  { value: "yellow", label: "Yellow", hex: "#d49b00" },
  { value: "orange", label: "Orange", hex: "#ec7211" },
  { value: "red", label: "Red", hex: "#d91515" },
];

const KEYBOARD_SHORTCUTS = [
  { keys: "Alt + S", action: "Focus Unified Search bar" },
  { keys: "Escape", action: "Close active menu, popover, or dialog" },
  { keys: "Enter", action: "Open selected search result" },
  { keys: "↑ / ↓", action: "Navigate Unified Search results" },
];

export interface UnifiedSettingsPageProps {
  accountId?: string;
}

export function UnifiedSettingsPage({ accountId = "111111111111" }: UnifiedSettingsPageProps) {
  const {
    route,
    navigate,
    regions,
    themeMode,
    densityMode,
    preferences,
    updatePreferences,
  } = useConsole();

  const initialTab = route.service === "settings" && route.view === "account" ? "account" : "user";
  const [activeTabId, setActiveTabId] = useState<"user" | "account">(initialTab);

  useEffect(() => {
    if (route.service === "settings") {
      setActiveTabId(route.view === "account" ? "account" : "user");
    }
  }, [route.service, route.view]);

  const handleTabChange = (nextTab: string) => {
    const tabId = nextTab === "account" ? "account" : "user";
    setActiveTabId(tabId);
    if (route.service === "settings") {
      navigate("settings", tabId);
    }
  };

  const regionOptions = useMemo(() => {
    const unique = Array.from(new Set([preferences.default_region, ...regions].filter(Boolean)));
    return unique.map((r) => ({
      value: r,
      label: `${regionDisplayName(r)} (${r})`,
    }));
  }, [regions, preferences.default_region]);

  const selectedDefaultRegion =
    regionOptions.find((o) => o.value === preferences.default_region) ?? regionOptions[0] ?? null;

  const activeAccountColor: ConsoleAccountColor =
    preferences.account_colors[accountId] ?? "none";

  const hiddenSet = useMemo(() => new Set(preferences.hidden_regions), [preferences.hidden_regions]);

  const toggleRegionVisibility = (region: string, visible: boolean) => {
    const nextHidden = visible
      ? preferences.hidden_regions.filter((r) => r !== region)
      : Array.from(new Set([...preferences.hidden_regions, region]));
    updatePreferences({ hidden_regions: nextHidden });
  };

  return (
    <ContentLayout
      header={
        <Header
          variant="h1"
          description="Customize display preferences, favorites bar layout, default region, and account visuals across sessions."
        >
          Unified Settings
        </Header>
      }
    >
      <Tabs
        activeTabId={activeTabId}
        onChange={({ detail }) => handleTabChange(detail.activeTabId)}
        tabs={[
          {
            id: "user",
            label: "User settings",
            content: (
              <SpaceBetween size="l">
                <Container header={<Header variant="h2">Display</Header>}>
                  <SpaceBetween size="l">
                    <FormField
                      label="Visual mode"
                      description="Choose how the console appears. Browser default follows your system preference."
                    >
                      <RadioGroup
                        value={themeMode}
                        onChange={({ detail }) =>
                          updatePreferences({ theme_mode: detail.value as ConsoleThemeMode })
                        }
                        items={[
                          { value: "light", label: "Light" },
                          { value: "dark", label: "Dark" },
                          { value: "system", label: "Browser default" },
                        ]}
                      />
                    </FormField>

                    <FormField
                      label="Density"
                      description="Adjust spacing and row height across tables and navigation panels."
                    >
                      <RadioGroup
                        value={densityMode}
                        onChange={({ detail }) =>
                          updatePreferences({ density_mode: detail.value as ConsoleDensityMode })
                        }
                        items={[
                          { value: "comfortable", label: "Comfortable" },
                          { value: "compact", label: "Compact" },
                        ]}
                      />
                    </FormField>
                  </SpaceBetween>
                </Container>

                <Container header={<Header variant="h2">Favorites bar</Header>}>
                  <SpaceBetween size="l">
                    <FormField
                      label="Favorites bar display"
                      description="Show service names alongside icons or save space with icons only."
                    >
                      <RadioGroup
                        value={preferences.favorites_display}
                        onChange={({ detail }) =>
                          updatePreferences({
                            favorites_display: detail.value as ConsoleFavoritesDisplay,
                          })
                        }
                        items={[
                          { value: "icon-and-text", label: "Icon and text" },
                          { value: "icon-only", label: "Icon only" },
                        ]}
                      />
                    </FormField>

                    <FormField
                      label="Favorites icon size"
                      description="Control the size of pinned service icons in the top navigation bar."
                    >
                      <RadioGroup
                        value={preferences.favorites_size}
                        onChange={({ detail }) =>
                          updatePreferences({
                            favorites_size: detail.value as ConsoleFavoritesSize,
                          })
                        }
                        items={[
                          { value: "small", label: "Small" },
                          { value: "large", label: "Large" },
                        ]}
                      />
                    </FormField>
                  </SpaceBetween>
                </Container>

                <Container header={<Header variant="h2">Localization and defaults</Header>}>
                  <FormField
                    label="Default region"
                    description="Region selected by default when launching a console session."
                  >
                    <Select
                      selectedOption={selectedDefaultRegion}
                      options={regionOptions}
                      onChange={({ detail }) => {
                        if (detail.selectedOption?.value) {
                          updatePreferences({ default_region: detail.selectedOption.value });
                        }
                      }}
                    />
                  </FormField>
                </Container>

                <Container header={<Header variant="h2">Keyboard shortcuts</Header>}>
                  <Table
                    variant="embedded"
                    items={KEYBOARD_SHORTCUTS}
                    columnDefinitions={[
                      {
                        id: "keys",
                        header: "Shortcut",
                        cell: (item) => (
                          <Box variant="code" fontWeight="bold">
                            {item.keys}
                          </Box>
                        ),
                      },
                      {
                        id: "action",
                        header: "Action",
                        cell: (item) => item.action,
                      },
                    ]}
                  />
                </Container>
              </SpaceBetween>
            ),
          },
          {
            id: "account",
            label: "Account settings",
            content: (
              <SpaceBetween size="l">
                <Container
                  header={
                    <Header
                      variant="h2"
                      description={`Visual color indicator for account ${accountId} in the navigation bar.`}
                    >
                      Account color
                    </Header>
                  }
                >
                  <FormField label="Select account color">
                    <RadioGroup
                      value={activeAccountColor}
                      onChange={({ detail }) =>
                        updatePreferences({
                          account_colors: {
                            [accountId]: detail.value as ConsoleAccountColor,
                          },
                        })
                      }
                      items={ACCOUNT_COLOR_OPTIONS.map((opt) => ({
                        value: opt.value,
                        label: (
                          <span style={{ display: "inline-flex", alignItems: "center", gap: 8 }}>
                            <span
                              aria-hidden="true"
                              style={{
                                display: "inline-block",
                                width: 12,
                                height: 12,
                                borderRadius: 2,
                                backgroundColor: opt.hex,
                                border:
                                  opt.value === "none"
                                    ? "1px dashed #687078"
                                    : "1px solid rgba(0, 0, 0, 0.2)",
                              }}
                            />
                            <span>{opt.label}</span>
                          </span>
                        ),
                      }))}
                    />
                  </FormField>
                </Container>

                <Container
                  header={
                    <Header
                      variant="h2"
                      description="Hide unused regions from the top navigation Region selector."
                    >
                      Region visibility
                    </Header>
                  }
                >
                  <SpaceBetween size="s">
                    {regions.map((region) => {
                      const isVisible = !hiddenSet.has(region);
                      return (
                        <Toggle
                          key={region}
                          checked={isVisible}
                          onChange={({ detail }) => toggleRegionVisibility(region, detail.checked)}
                        >
                          {regionDisplayName(region)} ({region})
                        </Toggle>
                      );
                    })}
                  </SpaceBetween>
                </Container>
              </SpaceBetween>
            ),
          },
        ]}
      />
    </ContentLayout>
  );
}
