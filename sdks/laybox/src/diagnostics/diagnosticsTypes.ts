// Diagnostics optional-package configuration (contract diagnostics.md "configuration shape"; isomorphic to unity DiagnosticsOptions).
// Four categories, same shape: enabled + endpoint; all off by default (zero-overhead philosophy: unconfigured means no-op).
// Resource context is host-injected; uncollected fields stay unset (null/undefined not sent).

/** The four diagnostic capabilities (contract "four capabilities and the Provider ecosystem"). */
export type DiagnosticsCategory = "crash" | "trace" | "performance" | "analytics";

/** Full category list (for iteration). */
export const DiagnosticsCategories: readonly DiagnosticsCategory[] = [
  "crash", "trace", "performance", "analytics",
];

/** Single-category switch: an empty endpoint is treated as unconfigured (contract: enabling must also configure the endpoint). */
export interface DiagnosticsCategoryOptions {
  enabled: boolean;
  endpoint: string | null;
}

/** Independent switches for the four categories, all off by default. */
export interface DiagnosticsOptions {
  crash: DiagnosticsCategoryOptions;
  trace: DiagnosticsCategoryOptions;
  performance: DiagnosticsCategoryOptions;
  analytics: DiagnosticsCategoryOptions;
}

/** All-off default configuration (explicit new, fields isomorphic). */
export function newDiagnosticsOptions(): DiagnosticsOptions {
  const off = (): DiagnosticsCategoryOptions => ({ enabled: false, endpoint: null });
  return { crash: off(), trace: off(), performance: off(), analytics: off() };
}

export function categoryOptionsOf(options: DiagnosticsOptions, category: DiagnosticsCategory): DiagnosticsCategoryOptions {
  switch (category) {
    case "crash": return options.crash;
    case "trace": return options.trace;
    case "performance": return options.performance;
    default: return options.analytics;
  }
}

/** Any category effectively enabled (switch on and endpoint configured) = instances needed; otherwise all no-op. */
export function anyEnabled(options: DiagnosticsOptions): boolean {
  for (const category of DiagnosticsCategories) {
    const o = categoryOptionsOf(options, category);
    if (o.enabled && o.endpoint != null && o.endpoint !== "") {
      return true;
    }
  }
  return false;
}

/** Resource context (host-injected; uncollected fields stay null and are not sent when serialized).
 *  Sensitive interface payloads never enter diagnostics collection (contract red line 5, this package has no such data path). */
export interface DiagnosticsResource {
  gameId?: string | null;
  env?: string | null;
  platform?: string | null;
  appVersion?: string | null;
  engineVersion?: string | null;
  sessionId?: string | null;
  osVersion?: string | null;
  deviceModel?: string | null;
}
