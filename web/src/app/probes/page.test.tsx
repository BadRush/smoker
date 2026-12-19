import React from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, waitFor } from "@testing-library/react";
import ProbesRedirectPage from "./page";

const mockRouter = { replace: vi.fn(), push: vi.fn() };

vi.mock("next/navigation", () => ({
  useRouter: () => mockRouter,
  usePathname: () => "/probes",
}));

describe("ProbesRedirectPage (/probes legacy route)", () => {
  afterEach(() => {
    cleanup();
    mockRouter.replace.mockReset();
  });

  it("redirects /probes cleanly to /cluster?tab=probes", async () => {
    render(<ProbesRedirectPage />);
    await waitFor(() => {
      expect(mockRouter.replace).toHaveBeenCalledWith("/cluster?tab=probes");
    });
  });
});
