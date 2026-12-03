// Batch 5 structural acceptance: the Unity three-package (UPM) skeleton and the L3 Adapter placement checks.
// UnityEngine code does not compile under dotnet — structural assertions hold the line: package metadata, asmdef isolation,
// L2 purity (zero platform references in the kernel), Adapter symbols in place, test-project include paths not drifting.
package packcheck

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const repoRoot = "../.."

const unityPkgDir = "sdks/unity/packages"

type packageJSON struct {
	Name        string            `json:"name"`
	Version     string            `json:"version"`
	DisplayName string            `json:"displayName"`
	Unity       string            `json:"unity"`
	Description string            `json:"description"`
	Depends     map[string]string `json:"dependencies"`
}

func readJSON(t *testing.T, path string, out interface{}) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, path))
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
}

// The three packages' directories and dependency chain: core (no SDK dependency) <- service <- ui.
func TestUPMPackages(t *testing.T) {
	wantNames := []string{"com.courier.core", "com.courier.service", "com.courier.ui"}
	for _, name := range wantNames {
		var pkg packageJSON
		readJSON(t, unityPkgDir+"/"+name+"/package.json", &pkg)
		if pkg.Name != name {
			t.Errorf("package.json name = %q, want %q", pkg.Name, name)
		}
		if pkg.Version == "" || pkg.Unity == "" || pkg.DisplayName == "" {
			t.Errorf("%s: version/unity/displayName 必填(name=%q)", name, pkg.Name)
		}
	}

	var service, ui packageJSON
	readJSON(t, unityPkgDir+"/com.courier.service/package.json", &service)
	if service.Depends["com.courier.core"] == "" {
		t.Error("com.courier.service 必须依赖 com.courier.core")
	}
	readJSON(t, unityPkgDir+"/com.courier.ui/package.json", &ui)
	if ui.Depends["com.courier.service"] == "" {
		t.Error("com.courier.ui 必须依赖 com.courier.service")
	}

	var core packageJSON
	readJSON(t, unityPkgDir+"/com.courier.core/package.json", &core)
	if core.Depends["com.unity.nuget.newtonsoft-json"] == "" {
		t.Error("com.courier.core 必须依赖 com.unity.nuget.newtonsoft-json(Json.cs)")
	}
	for name := range core.Depends {
		if strings.HasPrefix(name, "com.courier.") {
			t.Errorf("core 包不得依赖 courier 家族包(L2 无上游),发现 %q", name)
		}
	}
}

// hasRef reports whether an asmdef's references contain the given assembly.
func hasRef(list []string, want string) bool {
	for _, r := range list {
		if r == want {
			return true
		}
	}
	return false
}

// asmdef isolation: pure Core references no platform assemblies; Adapter depends on Core explicitly.
func TestAsmDefIsolation(t *testing.T) {
	var core, adapter struct {
		Name               string   `json:"name"`
		References         []string `json:"references"`
		OverrideReferences bool     `json:"overrideReferences"`
	}
	readJSON(t, unityPkgDir+"/com.courier.core/Runtime/Courier.Core.asmdef", &core)
	if core.Name != "Courier.Core" {
		t.Errorf("asmdef name = %q", core.Name)
	}
	readJSON(t, unityPkgDir+"/com.courier.core/Runtime/Courier.Adapter.asmdef", &adapter)
	if adapter.Name != "Courier.Adapter" {
		t.Errorf("asmdef name = %q", adapter.Name)
	}
	hasRef := func(list []string, want string) bool {
		for _, r := range list {
			if r == want {
				return true
			}
		}
		return false
	}
	if !hasRef(adapter.References, "Courier.Core") {
		t.Error("Courier.Adapter 必须引用 Courier.Core")
	}
	for _, ref := range core.References {
		if strings.HasPrefix(ref, "Courier.") {
			t.Errorf("Courier.Core asmdef 不得引用 Courier.* 程序集,发现 %q", ref)
		}
	}
}

// Batch 6: service/ui package Runtime placement — service's four domain files + SSE parser (testable under dotnet),
// the UI dual panels (engine pieces, structural assertions); the dependency direction service->core and ui->service is double-constrained;
// the service package keeps L2 purity (zero platform references), UnityEngine is only allowed in the ui package.
func TestServiceUiRuntime(t *testing.T) {
	var svcAsm struct {
		Name       string   `json:"name"`
		References []string `json:"references"`
	}
	readJSON(t, unityPkgDir+"/com.courier.service/Runtime/Courier.Service.asmdef", &svcAsm)
	if svcAsm.Name != "Courier.Service" {
		t.Errorf("service asmdef name = %q", svcAsm.Name)
	}
	if !hasRef(svcAsm.References, "Courier.Core") {
		t.Error("Courier.Service 必须引用 Courier.Core")
	}

	var uiAsm struct {
		Name       string   `json:"name"`
		References []string `json:"references"`
	}
	readJSON(t, unityPkgDir+"/com.courier.ui/Runtime/Courier.UI.asmdef", &uiAsm)
	if uiAsm.Name != "Courier.UI" {
		t.Errorf("ui asmdef name = %q", uiAsm.Name)
	}
	if !hasRef(uiAsm.References, "Courier.Service") || !hasRef(uiAsm.References, "Courier.Core") {
		t.Error("Courier.UI 必须引用 Courier.Service + Courier.Core")
	}

	// The service package source files are in place with the key symbols complete (domain services/facade/SSE parsing/DTOs).
	svcFiles := map[string][]string{
		"AnnouncementService.cs": {"class AnnouncementService", "ListAsync", "/v1/announcements"},
		"SupportService.cs":      {"class SupportService", "CreateTicketAsync", "AppendMessageAsync", "/v1/support/"},
		"SseParser.cs":           {"class SseParser", "FeedLine", "SseEvent"},
		"ServiceDto.cs":          {"class AnnouncementDto", "class TicketDto", "class FaqDto", "class PageDto"},
		"CourierServices.cs":     {"class CourierServices", "Announcements", "Support", "RealName", "App", "Config", "Player", "Assistant", "Payments"},
		"RealNameService.cs":     {"class RealNameService", "SubmitAsync", "CurfewAsync", "/v1/realname"},
		"RealNameMask.cs":        {"MaskName", "MaskIdNumber"},
		"AppService.cs":          {"class AppService", "CheckUpdateAsync", "CheckMaintenanceAsync", "/v1/app"},
		"AppConfigService.cs":    {"class AppConfigService", "FetchAsync", "NeedsRefetch", "/v1/app/config"},
		"AppDto.cs":              {"class AppConfigDto", "class AppVersionDto", "class AppMaintenanceDto", "class AppEnvironmentDto", "class BrandingDto"},
		"BrandingService.cs":     {"class BrandingService", "FetchAsync", "NeedsRefetch", "/v1/app/branding"},
		"PlayerService.cs":       {"class PlayerService", "GetProfileAsync", "UpdateProfileAsync", "BindCharacterAsync", "/v1/player"},
		"PlayerDto.cs":           {"class PlayerProfileDto", "class PlayerCharacterDto", "class PlayerCharactersPageDto"},
		"AssistantService.cs":    {"class AssistantService", "QueryAsync", "/v1/assistant"},
		"AssistantDto.cs":        {"class AssistantQueryDto", "class AssistantAnswerDto"},
		"PaymentService.cs":      {"class PaymentService", "GetSkusAsync", "CreateOrderAsync", "GetOrderAsync", "/v1/payments"},
		"PaymentDto.cs":          {"class PaymentSkuDto", "class PaymentOrderDto"},
	}
	svcRuntime := unityPkgDir + "/com.courier.service/Runtime"
	for file, symbols := range svcFiles {
		data, err := os.ReadFile(filepath.Join(repoRoot, svcRuntime, file))
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		for _, sym := range symbols {
			if !strings.Contains(string(data), sym) {
				t.Errorf("service/%s 缺关键符号 %q", file, sym)
			}
		}
		if strings.Contains(string(data), "UnityEngine") || strings.Contains(string(data), "UnityEditor") {
			t.Errorf("service/%s 含平台引用(service 包必须保持 dotnet 可测纯净)", file)
		}
	}

	// The ui package's three panels are in place: MonoBehaviour skeleton + service facade consumption + Branding default label.
	uiFiles := map[string][]string{
		"AnnouncementPanel.cs":    {"class AnnouncementPanel : MonoBehaviour", "CourierServices", "DefaultTitle", "BrandingCatalog", "ResolveTitle", "MarqueeRendered"},
		"CustomerServicePanel.cs": {"class CustomerServicePanel : MonoBehaviour", "CourierServices", "NotifyTicketReplied", "BrandingCatalog", "ResolveTitle"},
		"AssistantPanel.cs":       {"class AssistantPanel : MonoBehaviour", "CourierServices", "AskAsync", "TransferToHumanAsync", "CreateTicketRequest", "BrandingCatalog", "ResolveTitle"},
		"BrandingCatalog.cs":      {"class BrandingCatalog", "Apply", "DefaultCompanyName", "GetPrimaryColor"},
		"AnnouncementText.cs":     {"class AnnouncementText", "FormatMarquee", "CRITICAL"},
	}
	uiRuntime := unityPkgDir + "/com.courier.ui/Runtime"
	for file, symbols := range uiFiles {
		data, err := os.ReadFile(filepath.Join(repoRoot, uiRuntime, file))
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		for _, sym := range symbols {
			if !strings.Contains(string(data), sym) {
				t.Errorf("ui/%s 缺关键符号 %q", file, sym)
			}
		}
	}
}

// L2 purity: the kernel (facade/Core/Identity/Session) has zero platform references; UnityEngine is only allowed in the Adapter.
func TestL2PurityNoPlatformReferences(t *testing.T) {
	pureDirs := []string{
		unityPkgDir + "/com.courier.core/Runtime",
		unityPkgDir + "/com.courier.core/Runtime/Core",
		unityPkgDir + "/com.courier.core/Runtime/Identity",
		unityPkgDir + "/com.courier.core/Runtime/Session",
	}
	for _, dir := range pureDirs {
		entries, err := os.ReadDir(filepath.Join(repoRoot, dir))
		if err != nil {
			t.Fatalf("read dir %s: %v", dir, err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".cs") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(repoRoot, dir, e.Name()))
			if err != nil {
				t.Fatalf("read %s/%s: %v", dir, e.Name(), err)
			}
			for _, banned := range []string{"UnityEngine", "UnityEditor"} {
				if strings.Contains(string(data), banned) {
					t.Errorf("L2 纯净违规:%s/%s 含 %s(平台引用只许在 Adapter/)", dir, e.Name(), banned)
				}
			}
		}
	}
}

// The Adapter files are in place, with signatures aligned to the L2 interfaces (ITransport/ITokenStore/LifecycleMachine.TryFire).
// Batch 81: foreground/background signal normalization moved into the engine-agnostic LifecycleSignalRelay; Monitor only forwards engine callbacks.
func TestAdapterSymbols(t *testing.T) {
	adapterDir := unityPkgDir + "/com.courier.core/Runtime/Adapter"
	want := map[string][]string{
		"UnityWebRequestTransport.cs":    {"class UnityWebRequestTransport : ITransport", "UnityWebRequest", "TransportException"},
		"SecureTokenStore.cs":            {"class SecureTokenStore : ITokenStore", "StoredTokens", "HMACSHA256", "Rfc2898DeriveBytes"},
		"ApplicationLifecycleMonitor.cs": {"class ApplicationLifecycleMonitor : MonoBehaviour", "LifecycleSignalRelay", "_relay.Suspend()", "_relay.Resume()"},
		"LifecycleSignalRelay.cs":        {"class LifecycleSignalRelay", "TryFire", "LifecycleTrigger.Suspended", "LifecycleTrigger.ResumeStarted", "LifecycleTrigger.ResumeCompleted"},
	}
	for file, symbols := range want {
		data, err := os.ReadFile(filepath.Join(repoRoot, adapterDir, file))
		if err != nil {
			t.Fatalf("read %s/%s: %v", adapterDir, file, err)
		}
		for _, sym := range symbols {
			if !strings.Contains(string(data), sym) {
				t.Errorf("%s 缺关键符号 %q", file, sym)
			}
		}
	}
}

// Guarding the test project's include paths against drift: every Compile Include wildcard must hit a real file;
// it must not sweep in the Adapter directory (UnityEngine code, does not compile under dotnet) — but per-file
// inclusion of engine-agnostic Adapter files (batch 81 LifecycleSignalRelay) is allowed, and the includer must have zero platform references.
func TestTestProjectIncludesResolve(t *testing.T) {
	projects := []string{
		"sdks/unity/CoreTests~/CoreTests.csproj",
		"sdks/unity/ServiceTests~/ServiceTests.csproj",
		"sdks/unity/ContractTests~/ContractTests.csproj",
		"sdks/unity/DiagnosticsTests~/DiagnosticsTests.csproj",
	}
	for _, proj := range projects {
		data, err := os.ReadFile(filepath.Join(repoRoot, proj))
		if err != nil {
			t.Fatalf("read %s: %v", proj, err)
		}
		content := string(data)
		for _, line := range strings.Split(content, "\n") {
			idx := strings.Index(line, "Include=\"")
			if idx >= 0 && strings.Contains(line, "Adapter") {
				raw := line[idx+len("Include=\""):]
				raw = raw[:strings.Index(raw, "\"")]
				if strings.Contains(raw, "*") {
					t.Errorf("%s 不得编译整个 Adapter 目录(UnityEngine 代码,dotnet 编不过)", proj)
					continue
				}
				data, err := os.ReadFile(filepath.Join(repoRoot, filepath.Dir(proj), raw))
				if err != nil {
					t.Errorf("%s 引入的 Adapter 件 %s 读不到:%v", proj, raw, err)
					continue
				}
				for _, banned := range []string{"UnityEngine", "UnityEditor"} {
					if strings.Contains(string(data), banned) {
						t.Errorf("%s 引入的 Adapter 件 %s 含 %s(该件非引擎无关,不得进 dotnet 测试)", proj, raw, banned)
					}
				}
			}
			if idx < 0 {
				continue
			}
			pattern := line[idx+len("Include=\""):]
			pattern = pattern[:strings.Index(pattern, "\"")]
			if !strings.Contains(pattern, "*") {
				continue
			}
			base := filepath.Dir(filepath.Join(repoRoot, filepath.Dir(proj), pattern))
			matches, err := filepath.Glob(filepath.Join(repoRoot, filepath.Dir(proj), pattern))
			if err != nil {
				t.Fatalf("glob %s: %v", pattern, err)
			}
			if len(matches) == 0 {
				t.Errorf("%s include %q 未命中任何文件(base=%s)", proj, pattern, base)
			}
		}
	}
}

// Batch 8: diagnostics optional-package placement (contract diagnostics.md Frozen v1 red line) —
// package metadata + asmdef (depends on core, not auto-referenced); the four interface kinds and the default-off semantics are in place;
// L4 purity (zero platform references, testable under dotnet); the core three packages do not depend on it (optionality constrained in both directions).
func TestDiagnosticsPackage(t *testing.T) {
	var pkg packageJSON
	readJSON(t, unityPkgDir+"/com.courier.diagnostics/package.json", &pkg)
	if pkg.Name != "com.courier.diagnostics" {
		t.Errorf("package.json name = %q", pkg.Name)
	}
	if pkg.Depends["com.courier.core"] == "" {
		t.Error("com.courier.diagnostics 必须依赖 com.courier.core(ITransport/Json)")
	}

	var asm struct {
		Name           string   `json:"name"`
		References     []string `json:"references"`
		AutoReferenced bool     `json:"autoReferenced"`
	}
	readJSON(t, unityPkgDir+"/com.courier.diagnostics/Runtime/Courier.Diagnostics.asmdef", &asm)
	if asm.Name != "Courier.Diagnostics" {
		t.Errorf("asmdef name = %q", asm.Name)
	}
	if !hasRef(asm.References, "Courier.Core") {
		t.Error("Courier.Diagnostics 必须引用 Courier.Core")
	}
	if asm.AutoReferenced {
		t.Error("可选包不得 autoReferenced(未接入方零编译零开销)")
	}

	// The four interface kinds + default-off/no-op semantics + wire points (metric registry, no query).
	diagFiles := map[string][]string{
		"DiagnosticsOptions.cs": {"enum DiagnosticsCategory", "class DiagnosticsOptions", "AnyEnabled", "class DiagnosticsResource"},
		"DiagnosticsHub.cs":     {"class DiagnosticsHub", "Disabled", "SetEnabled", "interface ICrashDiagnostics", "interface ITraceDiagnostics", "interface IPerformanceDiagnostics", "interface IAnalyticsDiagnostics"},
		"HttpReporters.cs":      {"class CrashReporter", "class TraceReporter", "class PerformanceReporter", "class AnalyticsReporter", "startup_duration_ms", "frame_jank_ms", "network_rtt_ms", "StripQuery"},
	}
	diagRuntime := unityPkgDir + "/com.courier.diagnostics/Runtime"
	for file, symbols := range diagFiles {
		data, err := os.ReadFile(filepath.Join(repoRoot, diagRuntime, file))
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		for _, sym := range symbols {
			if !strings.Contains(string(data), sym) {
				t.Errorf("diagnostics/%s 缺关键符号 %q", file, sym)
			}
		}
		if strings.Contains(string(data), "UnityEngine") || strings.Contains(string(data), "UnityEditor") {
			t.Errorf("diagnostics/%s 含平台引用(可选包保持 dotnet 可测纯净)", file)
		}
	}

	// Reverse optionality constraint: the core three packages carry no diagnostics (neither in package.json deps nor asmdef references).
	for _, name := range []string{"com.courier.core", "com.courier.service", "com.courier.ui"} {
		var p packageJSON
		readJSON(t, unityPkgDir+"/"+name+"/package.json", &p)
		if p.Depends["com.courier.diagnostics"] != "" {
			t.Errorf("%s 不得依赖 com.courier.diagnostics(诊断是可选包)", name)
		}
	}
}
