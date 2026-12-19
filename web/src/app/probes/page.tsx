"use client";

import { useEffect } from "react";
import { useRouter } from "next/navigation";

export default function ProbesRedirectPage() {
  const router = useRouter();

  useEffect(() => {
    router.replace("/cluster?tab=probes");
  }, [router]);

  return null;
}
