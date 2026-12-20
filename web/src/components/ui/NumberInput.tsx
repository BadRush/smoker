"use client";

import React, { useEffect, useRef, useState } from "react";

export interface NumberInputProps
  extends Omit<
    React.InputHTMLAttributes<HTMLInputElement>,
    "type" | "value" | "defaultValue" | "onChange" | "min" | "max" | "step"
  > {
  value: number;
  onValueChange: (next: number) => void;
  min?: number;
  max?: number;
  step?: number;
  allowDecimal?: boolean;
  emptyFallback?: number;
}

function formatNumber(n: number): string {
  return Number.isFinite(n) ? String(n) : "0";
}

function clampValue(n: number, min?: number, max?: number): number {
  let out = n;
  if (min !== undefined && out < min) out = min;
  if (max !== undefined && out > max) out = max;
  return out;
}

function sanitizeDraft(
  raw: string,
  allowDecimal: boolean,
  allowNegative: boolean
): string {
  let out = "";
  let hasDot = false;
  for (let i = 0; i < raw.length; i++) {
    const ch = raw[i];
    if (ch >= "0" && ch <= "9") {
      out += ch;
    } else if (ch === "-" && allowNegative && out.length === 0) {
      out += ch;
    } else if (ch === "." && allowDecimal && !hasDot) {
      hasDot = true;
      out += ch;
    }
  }
  // Prevent "04" / "-04" while preserving "0", "-0", and "0.5"
  return out.replace(/^(-?)0+(\d)/, "$1$2");
}

/**
 * Reusable numeric/parameter input with frictionless UX:
 * - Single click or Tab focus selects the full current value so typing overwrites immediately.
 * - Clicking a second time inside an already-focused field places the caret normally.
 * - Keeps an internal string draft while typing so Backspace can clear the field cleanly
 *   and leading zeros ("04") never accumulate.
 * - Commits fallback & clamps to [min, max] on blur; supports ArrowUp/ArrowDown stepping.
 */
export function NumberInput({
  value,
  onValueChange,
  min,
  max,
  step = 1,
  allowDecimal = false,
  emptyFallback,
  onFocus,
  onMouseUp,
  onBlur,
  onKeyDown,
  ...rest
}: NumberInputProps) {
  const [draft, setDraft] = useState<string>(() => formatNumber(value));
  const focusedRef = useRef(false);
  const justFocusedRef = useRef(false);

  const allowNegative = min === undefined || min < 0;
  const fallback =
    emptyFallback !== undefined ? emptyFallback : min !== undefined && min > 0 ? min : 0;

  useEffect(() => {
    if (!focusedRef.current) {
      setDraft(formatNumber(value));
    }
  }, [value]);

  function commitCurrent(rawDraft: string) {
    const trimmed = rawDraft.trim();
    if (trimmed === "" || trimmed === "-" || trimmed === "." || trimmed === "-.") {
      const next = clampValue(fallback, min, max);
      setDraft(formatNumber(next));
      if (next !== value) {
        onValueChange(next);
      }
      return;
    }
    const parsed = Number(trimmed);
    if (!Number.isFinite(parsed)) {
      const next = clampValue(fallback, min, max);
      setDraft(formatNumber(next));
      if (next !== value) {
        onValueChange(next);
      }
      return;
    }
    const normalized = allowDecimal ? parsed : Math.trunc(parsed);
    const clamped = clampValue(normalized, min, max);
    setDraft(formatNumber(clamped));
    if (clamped !== value) {
      onValueChange(clamped);
    }
  }

  return (
    <input
      {...rest}
      type="text"
      role="spinbutton"
      inputMode={allowDecimal ? "decimal" : "numeric"}
      aria-valuenow={Number.isFinite(value) ? value : undefined}
      aria-valuemin={min}
      aria-valuemax={max}
      value={draft}
      onFocus={(e) => {
        focusedRef.current = true;
        justFocusedRef.current = true;
        e.currentTarget.select();
        onFocus?.(e);
      }}
      onMouseUp={(e) => {
        if (justFocusedRef.current) {
          e.preventDefault();
          justFocusedRef.current = false;
        }
        onMouseUp?.(e);
      }}
      onChange={(e) => {
        const cleaned = sanitizeDraft(e.target.value, allowDecimal, allowNegative);
        setDraft(cleaned);
        if (
          cleaned !== "" &&
          cleaned !== "-" &&
          cleaned !== "." &&
          cleaned !== "-."
        ) {
          const parsed = Number(cleaned);
          if (Number.isFinite(parsed)) {
            onValueChange(allowDecimal ? parsed : Math.trunc(parsed));
          }
        }
      }}
      onBlur={(e) => {
        focusedRef.current = false;
        justFocusedRef.current = false;
        commitCurrent(draft);
        onBlur?.(e);
      }}
      onKeyDown={(e) => {
        if (e.key === "ArrowUp" || e.key === "ArrowDown") {
          e.preventDefault();
          const base =
            draft === "" || !Number.isFinite(Number(draft)) ? value : Number(draft);
          const delta = e.key === "ArrowUp" ? step : -step;
          const rawNext = base + delta;
          const next = clampValue(
            allowDecimal ? Math.round(rawNext * 1000) / 1000 : Math.trunc(rawNext),
            min,
            max
          );
          setDraft(formatNumber(next));
          onValueChange(next);
          e.currentTarget.select();
        } else if (e.key === "Enter") {
          commitCurrent(draft);
        }
        onKeyDown?.(e);
      }}
    />
  );
}

/**
 * Small helper hook for plain text/numeric-string inputs (e.g. Telegram Thread ID or Custom Width)
 * to get the same single-click select-all UX without double-clicking.
 */
export function useSelectOnFocus() {
  const justFocusedRef = useRef(false);
  return {
    onFocus: (e: React.FocusEvent<HTMLInputElement>) => {
      justFocusedRef.current = true;
      e.currentTarget.select();
    },
    onMouseUp: (e: React.MouseEvent<HTMLInputElement>) => {
      if (justFocusedRef.current) {
        e.preventDefault();
        justFocusedRef.current = false;
      }
    },
    onBlur: () => {
      justFocusedRef.current = false;
    },
  };
}
