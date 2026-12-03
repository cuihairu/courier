// M3 App/Config domain DTOs (contracts app.md, config.md, branding.md Frozen v1).
// items/fields are arbitrary JSON values passed through as-is (the SDK performs no secondary validation — a changed integrator structure is a consumer error).

/** Remote config snapshot: configVersion (hot-reload criterion) + the full key-value set matching the conditions. */
export interface AppConfigDto {
  readonly configVersion: number;
  readonly items: Readonly<Record<string, unknown>>;
}

/** Branding material: version (hot-reload criterion) + business fields passed through (the SDK never interprets them; consumption lives entirely in integrator UI). */
export interface BrandingDto {
  readonly version: number;
  readonly [key: string]: unknown;
}

/** Version check: forceUpdate = appVersion < minVersion (decided server-side). */
export interface AppVersionDto {
  readonly latestVersion: string;
  readonly minVersion: string;
  readonly updateUrl?: string; // optional (an absent payload field means the key is absent; contract app.md)
  readonly forceUpdate: boolean;
}

/** Maintenance status: estimatedRecoveryAt/message optional (absent field means the key is missing). */
export interface AppMaintenanceDto {
  readonly inMaintenance: boolean;
  readonly estimatedRecoveryAt?: string;
  readonly message?: string;
}

/** Environment echo: initialization verification (to diagnose being wired to the wrong environment). */
export interface AppEnvironmentDto {
  readonly gameId: string;
  readonly env: string;
}
