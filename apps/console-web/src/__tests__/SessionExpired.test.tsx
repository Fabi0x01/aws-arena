import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { SessionExpired } from "../components/SessionExpired";

describe("SessionExpired", () => {
  it("renders expired message and link back to Arena portal", () => {
    render(<SessionExpired />);
    expect(screen.getByRole("heading", { name: /session expired/i })).toBeInTheDocument();
    const link = screen.getByRole("link", { name: /return to arena/i });
    expect(link).toHaveAttribute("href", "http://localhost:8080");
  });
});
