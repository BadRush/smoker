"use client";

import { useEffect, useState } from "react";

export const MOBILE_VIEWPORT_MAX_PX = 640;

export interface ViewportSize {
  width: number;
  height: number;
  isMobile: boolean;
  isLandscapePhone: boolean;
  ready: boolean;
}

const DEFAULT_VIEWPORT: ViewportSize = {
  width: 1280,
  height: 800,
  isMobile: false,
  isLandscapePhone: false,
  ready: false,
};

function readViewport(): ViewportSize {
  if (typeof window === "undefined") {
    return DEFAULT_VIEWPORT;
  }
  const width = Math.max(320, Math.floor(window.innerWidth || 1280));
  const height = Math.max(320, Math.floor(window.innerHeight || 800));
  return {
    width,
    height,
    isMobile: width < MOBILE_VIEWPORT_MAX_PX,
    isLandscapePhone: width >= MOBILE_VIEWPORT_MAX_PX && width < 920 && height < 500,
    ready: true,
  };
}

/**
 * Hydration-safe viewport hook tracking live browser width/height across resize and rotation.
 */
export function useViewport(): ViewportSize {
  const [vp, setVp] = useState<ViewportSize>(DEFAULT_VIEWPORT);

  useEffect(() => {
    const sync = () => {
      const next = readViewport();
      setVp((prev) =>
        prev.ready === next.ready &&
        prev.width === next.width &&
        prev.height === next.height
          ? prev
          : next
      );
    };
    sync();
    window.addEventListener("resize", sync);
    window.addEventListener("orientationchange", sync);
    return () => {
      window.removeEventListener("resize", sync);
      window.removeEventListener("orientationchange", sync);
    };
  }, []);

  return vp;
}
