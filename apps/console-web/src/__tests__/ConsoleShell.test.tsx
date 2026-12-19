import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { SwitchRoleModal } from "../components/SwitchRoleModal";

describe("SwitchRoleModal", () => {
  it("surfaces real 403 sts:AssumeRole error without switching silently", async () => {
    const onSwitched = vi.fn();
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue({
        ok: false,
        status: 403,
        json: async () => ({ error: "AccessDenied: trust policy rejected caller" }),
      }),
    );

    render(<SwitchRoleModal visible onDismiss={() => {}} onSwitched={onSwitched} />);
    fireEvent.change(screen.getByLabelText(/role arn/i), {
      target: { value: "arn:aws:iam::111111111111:role/Locked" },
    });
    fireEvent.click(screen.getByRole("button", { name: /switch role/i }));

    await waitFor(() => {
      expect(screen.getByText(/AccessDenied: trust policy rejected caller/i)).toBeInTheDocument();
    });
    expect(onSwitched).not.toHaveBeenCalled();
  });
});
