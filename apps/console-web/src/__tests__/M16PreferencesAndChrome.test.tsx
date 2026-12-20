import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ConsoleProvider, useConsole } from "../context/ConsoleContext";
import { UnifiedSettingsPage } from "../pages/UnifiedSettingsPage";
import type { ConsolePreferences } from "../api";

function PrefsInspector() {
  const { themeMode, effectiveThemeMode, favorites, preferences } = useConsole();
  return (
    <div>
      <span data-testid="theme-mode">{themeMode}</span>
      <span data-testid="effective-theme">{effectiveThemeMode}</span>
      <span data-testid="favorites">{favorites.join(",")}</span>
      <span data-testid="account-color">{preferences.account_colors["111111111111"] ?? "none"}</span>
    </div>
  );
}

const BASE_PREFS: ConsolePreferences = {
  theme_mode: "light",
  density_mode: "comfortable",
  favorites: ["iam", "vpc", "ec2", "s3", "lambda", "cloudwatch"],
  favorites_display: "icon-and-text",
  favorites_size: "small",
  recently_visited: ["ec2", "vpc", "iam", "s3"],
  account_colors: { "111111111111": "teal" },
  home_layout: [{ id: "recently-visited", columnSpan: 2, rowSpan: 3 }],
  hidden_regions: [],
  default_region: "us-east-1",
  role_history: [],
};

describe("M16 server-persisted preferences and Unified Settings page", () => {
  let fetchMock: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    window.localStorage.clear();
    window.location.hash = "#settings/user";
    fetchMock = vi.fn(async (_url: string, init?: RequestInit) => {
      if (init?.method === "PUT") {
        const body = init.body ? JSON.parse(String(init.body)) : {};
        return new Response(JSON.stringify({ ...BASE_PREFS, ...body }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify(BASE_PREFS), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });
    vi.stubGlobal("fetch", fetchMock);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("hydrates ConsoleProvider preferences from GET /api/console/preferences even with empty localStorage", async () => {
    const serverPrefs: ConsolePreferences = {
      ...BASE_PREFS,
      theme_mode: "dark",
      favorites: ["s3", "rds"],
      account_colors: { "111111111111": "orange" },
    };
    fetchMock.mockImplementationOnce(async () =>
      new Response(JSON.stringify(serverPrefs), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );

    render(
      <ConsoleProvider regions={["us-east-1", "us-west-2"]}>
        <PrefsInspector />
      </ConsoleProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("theme-mode")).toHaveTextContent("dark");
      expect(screen.getByTestId("effective-theme")).toHaveTextContent("dark");
      expect(screen.getByTestId("favorites")).toHaveTextContent("s3,rds");
      expect(screen.getByTestId("account-color")).toHaveTextContent("orange");
    });
    expect(document.documentElement.dataset.arenaTheme).toBe("dark");
  });

  it("switches between User settings and Account settings tabs and saves changes via PUT /api/console/preferences", async () => {
    render(
      <ConsoleProvider regions={["us-east-1", "us-west-2", "eu-west-1"]}>
        <UnifiedSettingsPage accountId="111111111111" />
      </ConsoleProvider>,
    );

    // Wait for initial hydration.
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/console/preferences",
        expect.objectContaining({ credentials: "same-origin" }),
      );
    });

    // User settings tab: change Favorites bar display to Icon only.
    expect(screen.getByRole("tab", { name: /User settings/i })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /Account settings/i })).toBeInTheDocument();

    const iconOnlyRadio = screen.getByRole("radio", { name: /Icon only/i });
    fireEvent.click(iconOnlyRadio);

    // Switch to Account settings tab and change Account Color to Red.
    fireEvent.click(screen.getByRole("tab", { name: /Account settings/i }));

    const redRadio = await screen.findByRole("radio", { name: /^Red$/i });
    fireEvent.click(redRadio);

    await waitFor(() => {
      const putCalls = fetchMock.mock.calls.filter(
        ([url, init]) => url === "/api/console/preferences" && (init as RequestInit | undefined)?.method === "PUT",
      );
      expect(putCalls.length).toBeGreaterThan(0);
      const merged = putCalls.reduce<Record<string, unknown>>((acc, [, init]) => {
        const body = JSON.parse(String((init as RequestInit).body));
        return { ...acc, ...body };
      }, {});
      expect(merged.favorites_display).toBe("icon-only");
      expect((merged.account_colors as Record<string, string>)?.["111111111111"]).toBe("red");
    });
  });
});
