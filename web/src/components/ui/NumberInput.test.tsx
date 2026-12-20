import React, { useState } from "react";
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { NumberInput } from "./NumberInput";

function Harness({
  initial = 0,
  min = 0,
  max = 10000,
  emptyFallback,
  allowDecimal = false,
}: {
  initial?: number;
  min?: number;
  max?: number;
  emptyFallback?: number;
  allowDecimal?: boolean;
}) {
  const [val, setVal] = useState(initial);
  return (
    <div>
      <NumberInput
        aria-label="Test number"
        value={val}
        onValueChange={setVal}
        min={min}
        max={max}
        emptyFallback={emptyFallback}
        allowDecimal={allowDecimal}
      />
      <output data-testid="committed">{val}</output>
    </div>
  );
}

describe("NumberInput", () => {
  afterEach(() => {
    cleanup();
  });

  it("single-click focus selects value so typing overwrites immediately without 04 leading zero", async () => {
    const user = userEvent.setup();
    render(<Harness initial={0} min={0} max={10000} />);

    const input = screen.getByLabelText("Test number") as HTMLInputElement;
    expect(input.value).toBe("0");

    // Single click selects "0", typing "4" directly replaces it with "4" (never "04")
    await user.click(input);
    await user.keyboard("4");
    expect(input.value).toBe("4");
    expect(screen.getByTestId("committed")).toHaveTextContent("4");
  });

  it("strips leading zeros even if user types after an unselected 0", () => {
    render(<Harness initial={0} min={0} max={10000} />);
    const input = screen.getByLabelText("Test number") as HTMLInputElement;

    fireEvent.focus(input);
    fireEvent.change(input, { target: { value: "04" } });
    expect(input.value).toBe("4");
    expect(screen.getByTestId("committed")).toHaveTextContent("4");
  });

  it("allows clearing to empty while typing and restores fallback + clamps on blur", async () => {
    const user = userEvent.setup();
    render(<Harness initial={5} min={1} max={300} emptyFallback={5} />);

    const input = screen.getByLabelText("Test number") as HTMLInputElement;
    await user.click(input);
    await user.keyboard("{Backspace}");
    expect(input.value).toBe("");

    await user.tab();
    expect(input.value).toBe("5");
    expect(screen.getByTestId("committed")).toHaveTextContent("5");

    // Out-of-range high value clamps to max on blur
    await user.click(input);
    await user.keyboard("999");
    await user.tab();
    expect(input.value).toBe("300");
    expect(screen.getByTestId("committed")).toHaveTextContent("300");
  });

  it("supports decimals when allowDecimal is enabled and ArrowUp/ArrowDown stepping", async () => {
    const user = userEvent.setup();
    render(<Harness initial={0} min={0} max={100} allowDecimal />);

    const input = screen.getByLabelText("Test number") as HTMLInputElement;
    await user.click(input);
    await user.keyboard("0.5");
    expect(input.value).toBe("0.5");
    expect(screen.getByTestId("committed")).toHaveTextContent("0.5");

    await user.keyboard("{ArrowUp}");
    expect(input.value).toBe("1.5");
    expect(screen.getByTestId("committed")).toHaveTextContent("1.5");
  });
});
