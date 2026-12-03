// UI package branding catalog (branding.md contract: fallback rules land in the UI — Core/Service stay interpretation-free).
// The host calls applyBranding at startup and when a branding.updated event arrives (hot swap: ignored when version is unchanged);
// panels read the current branding via tryGetString/get*, and any missing field falls back to the Courier built-in default labels.
import type { BrandingDto } from "../service/appDto.ts";

/** Courier default labels (contract "fallback rules": built-in defaults for when the whole capability is unwired or a field is missing). */
export const BrandingDefaults = {
  companyName: "Courier",
  productTitle: "Courier",
  primaryColor: "#4C8DFF",
  supportLabel: "联系客服",
} as const;

let current: BrandingDto | null = null;
let version = -1;

/** Currently active branding version; -1 = never applied (all defaults). */
export function currentBrandingVersion(): number {
  return version;
}

/** Apply branding material (hot-swap entry point): null or an unchanged version is ignored. */
export function applyBranding(branding: BrandingDto | null | undefined): void {
  if (branding == null || branding.version === version) {
    return;
  }
  current = branding;
  version = branding.version;
}

/** Read a string field (null when missing) — consumers chain their own fallback with it. */
export function tryGetString(field: string): string | null {
  const value = current?.[field];
  return typeof value === "string" ? value : null;
}

/** Company name (falls back to the Courier default when missing). */
export function getCompanyName(): string {
  return tryGetString("companyName") ?? BrandingDefaults.companyName;
}

/** Product name (falls back to the Courier default when missing). */
export function getProductTitle(): string {
  return tryGetString("productName") ?? BrandingDefaults.productTitle;
}

/** Theme color (falls back to the Courier default when missing; #RRGGBB; nested under theme.primaryColor). */
export function getPrimaryColor(): string {
  const theme = current?.["theme"];
  if (theme != null && typeof theme === "object") {
    const color = (theme as Record<string, unknown>)["primaryColor"];
    if (typeof color === "string" && color !== "") {
      return color;
    }
  }
  return BrandingDefaults.primaryColor;
}

/** Customer-service entry label (falls back to the Courier default when missing). */
export function getSupportLabel(): string {
  return tryGetString("supportEntryLabel") ?? BrandingDefaults.supportLabel;
}

/** Clear branding (for host reset/testing; returns to the all-defaults state). */
export function resetBranding(): void {
  current = null;
  version = -1;
}
