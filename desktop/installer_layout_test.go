package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/releaseversion"
)

func TestInstallerTransactionOrderAndLegacySafety(t *testing.T) {
	data, err := os.ReadFile("build/windows/nsis/project.nsi")
	if err != nil {
		t.Fatal(err)
	}
	script := strings.ReplaceAll(string(data), "\r\n", "\n")
	start := strings.Index(script, "\nSection\n")
	end := strings.Index(script, `Section "uninstall"`)
	if start < 0 || end < start {
		t.Fatal("missing installer section")
	}
	section := script[start:end]
	arm, stop := strings.Index(section, `StrCpy $HypoMuxSetupOperation "network-recovery"`), strings.Index(section, "Call StopCoreServiceForUpgrade")
	if arm < 0 || stop <= arm || !strings.Contains(section[arm:stop], "Call RunSetupTransaction") {
		t.Fatal("network recovery must be journaled before stopping the service")
	}
	previous := -1
	for _, step := range []string{`Call EnsureWebViewRuntime`, `StrCpy $HypoMuxSetupOperation "begin"`, `Call CloseRunningHypoMux`, `StrCpy $HypoMuxSetupOperation "network-recovery"`, `Call StopCoreServiceForUpgrade`, `Call RecoverPreviousWailsInstallation`, `Call RecoverLegacyV22Network`, `Call RecoverWailsInstallations`, `Call StopCoreProcessesForUpgrade`, `StrCpy $HypoMuxSetupOperation "apply"`, `install-service --desktop`, `--core-service-self-test`, `!insertmacro HypoMuxWriteRegistration`, `StrCpy $HypoMuxSetupOperation "commit"`, `Call RemoveLegacyInstallations`, `Call RemovePreviousWailsInstallation`, `Call RemoveLegacyAutostartTask`} {
		at := strings.Index(section, step)
		if at <= previous {
			t.Fatalf("unsafe/missing step %q at %d after %d", step, at, previous)
		}
		previous = at
	}
	for _, required := range []string{`!define UNINST_KEY_NAME "HypoMux"`, `InstallDir ""`, `Function .onInstFailed`, `!define MUI_CUSTOMFUNCTION_ABORT RollbackSetupTransaction`, `--setup-transaction rollback`, `--setup-transaction recover`, `IfErrors registrationFailed`} {
		if !strings.Contains(script, required) {
			t.Fatalf("missing %q", required)
		}
	}
	for _, unsafe := range []string{`Call PrepareProtectedCoreDirectory`, `ExecWait '$0 /S'`, `ExecWait '$0 /VERYSILENT`, `RMDir /r "$PROGRAMFILES64\HypoMux\HypoMux"`, `!insertmacro wails.webview2runtime`} {
		if strings.Contains(script[:end], unsafe) {
			t.Fatalf("unsafe pre-commit operation remains %q", unsafe)
		}
	}
}

func TestInstallerMigratesRegisteredWailsInstallWhenDirectoryChanges(t *testing.T) {
	data, err := os.ReadFile("build/windows/nsis/project.nsi")
	if err != nil {
		t.Fatal(err)
	}
	script := strings.ReplaceAll(string(data), "\r\n", "\n")
	captureAt := strings.Index(script, `ReadRegStr $HypoMuxPreviousInstallDir HKLM "${UNINST_KEY}" "InstallLocation"`)
	compareAt := strings.Index(script, `Call DetermineInstallPathChange`)
	recoverAt := strings.Index(script, `Call RecoverPreviousWailsInstallation`)
	copyAt := strings.Index(script, `StrCpy $HypoMuxSetupOperation "apply"`)
	commitAt := strings.Index(script, `StrCpy $HypoMuxSetupOperation "commit"`)
	removeAt := strings.Index(script, `Call RemovePreviousWailsInstallation`)
	if strings.Contains(script, `WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Run"`) {
		t.Fatal("autostart must be verified as part of the native commit")
	}
	if captureAt < 0 || compareAt <= captureAt || recoverAt <= compareAt || copyAt <= recoverAt || commitAt <= copyAt || removeAt <= commitAt {
		t.Fatalf(
			"changed-directory migration order is unsafe: capture=%d compare=%d recover=%d copy=%d commit=%d remove=%d",
			captureAt,
			compareAt,
			recoverAt,
			copyAt,
			commitAt,
			removeAt,
		)
	}
	comparison, err := os.ReadFile("build/windows/nsis/compare-install-directories.ps1")
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{
		`GetFileInformationByHandle`,
		`VolumeSerialNumber`,
		`FileIndexHigh`,
		`FileIndexLow`,
		`FileFlagBackupSemantics`,
	} {
		if !strings.Contains(string(comparison), required) {
			t.Fatalf("directory identity comparison is missing %q", required)
		}
	}
	for _, unsafe := range []string{
		`RMDir /r "$HypoMuxPreviousInstallDir"`,
		`RMDir /r "$2"`,
	} {
		if strings.Contains(script, unsafe) {
			t.Fatalf("changed-directory migration recursively removes the previous path via %q", unsafe)
		}
	}
}

func TestUninstallRecoveryPrecedesRemoval(t *testing.T) {
	b, err := os.ReadFile("build/windows/nsis/project.nsi")
	if err != nil {
		t.Fatal(err)
	}
	script := string(b)
	if !strings.Contains(script, `--setup-transaction cancel-prepared`) {
		t.Fatal("a blocked close must not stop another user's service during rollback")
	}
	_, section, ok := strings.Cut(script, `Section "uninstall"`)
	if !ok {
		t.Fatal("missing uninstall section")
	}
	for _, required := range []string{
		`--setup-transaction close`, `Abort "$(RunningAppCloseFailed)"`, `Call un.RecoverNetwork`,
		`Call un.RemoveLegacyAutostartTask`, `remove-service`, `Delete "$INSTDIR\hypomux-cli.exe"`,
		`IfErrors unFilesFailed`, `!insertmacro wails.deleteUninstaller`,
	} {
		_, section, ok = strings.Cut(section, required)
		if !ok {
			t.Fatalf("missing or out of order: %s", required)
		}
	}
}

func TestMachineInstallerSeparatesProtectedServiceFromCustomDesktopPath(t *testing.T) {
	data, err := os.ReadFile("build/windows/nsis/project.nsi")
	if err != nil {
		t.Fatal(err)
	}
	script := strings.ReplaceAll(string(data), "\r\n", "\n")
	applyAt := strings.Index(script, `StrCpy $HypoMuxSetupOperation "apply"`)
	installAt := strings.Index(script, `"${HYPOMUX_PROTECTED_CORE_BIN}\hypomux-engine.exe" install-service --desktop`)
	if applyAt < 0 || installAt <= applyAt {
		t.Fatal("protected payload must be transactionally applied before service registration")
	}
	if strings.Contains(script, `"$INSTDIR\bin\hypomux-engine.exe" install-service`) {
		t.Fatal("machine service still runs from the user-selected application directory")
	}
	if strings.Contains(script, `RMDir /r $INSTDIR`) || strings.Contains(script, `RMDir /r "$INSTDIR"`) {
		t.Fatal("uninstaller still recursively removes the user-selected application directory")
	}

	protection, err := os.ReadFile("internal/setup/platform_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{`secureDirectory`, `FILE_ATTRIBUTE_REPARSE_POINT`, `SetNamedSecurityInfo`, `PROTECTED_DACL_SECURITY_INFORMATION`, `NumberOfLinks`, `O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;GRGX;;;BU)`} {
		if !strings.Contains(string(protection), required) {
			t.Fatalf("missing native ACL guard %q", required)
		}
	}
}

func TestInstallerClearsInheritedPowerShellModulePath(t *testing.T) {
	data, err := os.ReadFile("build/windows/nsis/project.nsi")
	if err != nil {
		t.Fatal(err)
	}
	script := strings.ReplaceAll(string(data), "\r\n", "\n")
	if !strings.Contains(script, `System::Call 'kernel32::SetEnvironmentVariable(t "PSModulePath", p 0)'`) {
		t.Fatal("installer does not clear the inherited PowerShell module path")
	}
	if count := strings.Count(script, `!insertmacro HypoMuxClearInheritedPSModulePath`); count != 2 {
		t.Fatalf("installer and uninstaller must both clear the inherited PowerShell module path, got %d calls", count)
	}
}

func TestInstallerWindowsVersionCheckIsForwardCompatible(t *testing.T) {
	data, err := os.ReadFile("build/windows/nsis/project.nsi")
	if err != nil {
		t.Fatal(err)
	}
	script := strings.ReplaceAll(string(data), "\r\n", "\n")
	for _, required := range []string{
		`ManifestSupportedOS Win10`,
		`Function HypoMuxCheckPlatform`,
		`Call HypoMuxCheckPlatform`,
		`CurrentMajorVersionNumber`,
		`CurrentBuildNumber`,
		`IntCmp $0 10240 hypoMuxPlatformArchitecture hypoMuxPlatformUnsupportedWindows hypoMuxPlatformArchitecture`,
		`${IsNativeAMD64}`,
		`${IsNativeARM64}`,
		`SetErrorLevel 64`,
		`SetErrorLevel 65`,
	} {
		if !strings.Contains(script, required) {
			t.Fatalf("forward-compatible Windows platform check is missing %q", required)
		}
	}
	if strings.Contains(script, `!insertmacro wails.checkArchitecture`) {
		t.Fatal("installer still delegates version rejection to the generated Wails macro")
	}
}

func TestInstallerCoreShutdownBarrierIsPathScopedAndBounded(t *testing.T) {
	data, err := os.ReadFile("build/windows/nsis/stop-core-for-upgrade.ps1")
	if err != nil {
		t.Fatal(err)
	}
	script := strings.ReplaceAll(string(data), "\r\n", "\n")
	for _, required := range []string{
		`[System.IO.Path]::GetFullPath($_.Path).Equals(`,
		`[System.StringComparison]::OrdinalIgnoreCase`,
		`Stop-Process -Id $process.Id -Force -ErrorAction Stop`,
		`[System.IO.FileAccess]::Write`,
		`[System.IO.FileShare]::Read -bor [System.IO.FileShare]::Delete`,
		`exit 10`,
		`exit 11`,
		`[DateTime]::UtcNow -lt $deadline`,
	} {
		if !strings.Contains(script, required) {
			t.Fatalf("Core shutdown barrier is missing safety guard %q", required)
		}
	}
	if strings.Contains(script, `[System.IO.FileShare]::None`) {
		t.Fatal("Core shutdown barrier still rejects harmless shared readers")
	}

	installerData, err := os.ReadFile("build/windows/nsis/project.nsi")
	if err != nil {
		t.Fatal(err)
	}
	installer := string(installerData)
	for _, required := range []string{
		`MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "$(CoreProcessStopFailed)$\r$\n$\r$\n$(CoreCheckDetails)" IDRETRY stopCoreProcessesRetry`,
		`System::Call 'kernel32::CreateMutex(`,
		`SetErrorLevel 66`,
	} {
		if !strings.Contains(installer, required) {
			t.Fatalf("installer lock recovery is missing %q", required)
		}
	}
	if count := strings.Count(installer, `!insertmacro HypoMuxEnsureSingleInstaller`); count != 2 {
		t.Fatalf("installer and uninstaller must share the single-instance mutex, got %d calls", count)
	}
}

func TestLegacyRecoveryIsNarrowlyScoped(t *testing.T) {
	data, err := os.ReadFile("build/windows/nsis/legacy-v22-recover.ps1")
	if err != nil {
		t.Fatal(err)
	}
	script := strings.ReplaceAll(string(data), "\r\n", "\n")
	for _, required := range []string{
		`StartsWith($ownedRoot, [System.StringComparison]::OrdinalIgnoreCase)`,
		`Where-Object InterfaceAlias -EQ 'HypoMux-Tun'`,
		`Join-Path $DataRoot 'config.json'`,
		`[string]$current.ProxyServer -ne $expected`,
	} {
		if !strings.Contains(script, required) {
			t.Fatalf("legacy recovery is missing safety guard %q", required)
		}
	}
}

func TestReleasePublishesLegacyUpdaterCompatibleInstallerName(t *testing.T) {
	data, err := os.ReadFile("../.github/workflows/build.yml")
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(data)
	if !strings.Contains(workflow, `version="${GITHUB_REF_NAME#v}"`) ||
		!strings.Contains(workflow, `HypoMux_Setup_${version}.exe`) {
		t.Fatal("release workflow does not publish the installer name recognized by v2.2.0")
	}
	for _, required := range []string{
		`INSTALLER_PATH: desktop/bin/hypomux-amd64-installer.exe`,
		`cp artifacts/hypomux-amd64-installer.exe "artifacts/HypoMux_Setup_${version}.exe"`,
	} {
		if !strings.Contains(workflow, required) {
			t.Fatalf("release workflow installer casing is inconsistent: missing %q", required)
		}
	}
	taskData, err := os.ReadFile("build/windows/Taskfile.yml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(taskData), `--input "{{.BIN_DIR}}/{{.APP_NAME}}-{{.ARCH}}-installer.exe"`) {
		t.Fatal("local installer signing task does not target the packaged NSIS artifact")
	}
}

func TestWorkflowsPinActionsAndIsolateManifestKey(t *testing.T) {
	files, err := filepath.Glob("../.github/workflows/*.yml")
	if err != nil || len(files) == 0 {
		t.Fatalf("missing workflows: %v", err)
	}
	pinned := regexp.MustCompile(`^[^@ ]+@[0-9a-f]{40}(\s+#.*)?$`)
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		workflow := string(data)
		for line := range strings.Lines(workflow) {
			ref, ok := strings.CutPrefix(strings.TrimPrefix(strings.TrimSpace(line), "- "), "uses: ")
			if ok && !strings.HasPrefix(ref, "./") && !pinned.MatchString(ref) {
				t.Errorf("%s: unpinned action %s", path, ref)
			}
		}
		if strings.Contains(workflow, "secrets.UPDATE_MANIFEST_ED25519_PRIVATE_KEY") {
			t.Errorf("%s still uses the old repository signing secret", path)
		}
	}
}

func TestReleasePublishesOneSignedInstallerThenUpdatesSignedChannel(t *testing.T) {
	data, err := os.ReadFile("../.github/workflows/build.yml")
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(data)
	for _, required := range []string{
		`installer_sha256="$(sha256sum "${installer_path}" | awk '{print $1}')"`,
		`schema_version: 1`,
		`urls: [$cnb_url, $github_url]`,
		`artifacts/latest.json`,
		`artifacts/latest.json.sig`,
		"  release:\n    name: Publish signed installer and Linux gateways\n    environment: release-signing",
		`UPDATE_MANIFEST_ED25519_PRIVATE_KEY: ${{ secrets.RELEASE_MANIFEST_ED25519_PRIVATE_KEY }}`,
		`go -C desktop run ./cmd/update-manifest-sign`,
		`docker.cnb.cool/looc/git-cnb@sha256:c254172bb9d6025733a0e2991b4a99af8c46aeedcadcb468788ef5a0dc00275c`,
		`secrets.CNB_TOKEN`,
		`cnb release get -t "${tag}"`,
		`cnb release create -t "${tag}"`,
		`release asset-upload -t "${tag}" "${missing[@]}"`,
		`HYPOMUX_SIGNED_INSTALLER_TEST`,
		`git push origin "${channel_commit}:${channel_ref}"`,
		`git push cnb "${channel_commit}:${channel_ref}"`,
		`https://raw.githubusercontent.com/Hypostasis-Cat/HypoMux/${{ steps.version.outputs.channel }}/latest.json`,
		`https://cnb.cool/Hypostasis-Cat/HypoMux/-/git/raw/${{ steps.version.outputs.channel }}/latest.json`,
		`-verify-only`,
	} {
		if !strings.Contains(workflow, required) {
			t.Fatalf("dual-source release workflow is missing %q", required)
		}
	}
	if strings.Count(workflow, `cp artifacts/hypomux-amd64-installer.exe`) != 1 {
		t.Fatal("release workflow must stage exactly one signed installer for both mirrors")
	}
	if strings.Contains(workflow, `docker.cnb.cool/looc/git-cnb:1.2.0`) {
		t.Fatal("release workflow uses a nonexistent mutable git-cnb image tag")
	}
	if strings.Contains(workflow, `files: artifacts/latest.json`) ||
		strings.Contains(workflow, `release asset-upload -t "${tag}" -f artifacts/latest.json`) {
		t.Fatal("release workflow exposes update metadata as Release assets")
	}
	if strings.Contains(workflow, `for attempt in $(seq 1 20)`) ||
		strings.Contains(workflow, `retrying in 15 seconds`) {
		t.Fatal("release workflow still waits for asynchronous CNB tag mirroring")
	}
	verifyAssets := strings.Index(workflow, `- name: Verify all Release assets on GitHub and CNB`)
	publishChannel := strings.Index(workflow, `- name: Publish signed update channel to GitHub and CNB`)
	if verifyAssets < 0 || publishChannel < 0 || publishChannel < verifyAssets {
		t.Fatal("update-channel must be published only after all Release assets are verified on both mirrors")
	}
}

func TestGatewayReleaseAssetsStaySeparateFromWindowsUpdate(t *testing.T) {
	data, err := os.ReadFile("../.github/workflows/build.yml")
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(data)
	_, release, ok := strings.Cut(workflow, "\n  release:\n")
	if !ok || !strings.Contains(release, `inputs.signing_mode == 'publish' && startsWith(github.ref, 'refs/tags/v')`) {
		t.Fatal("publishing requires an explicit version-tag dispatch")
	}
	for _, required := range []string{
		`DESKTOP_VERSION: ${{ needs.build.outputs.desktop_version }}`,
		`if [[ "${DESKTOP_VERSION}" != "${version}" ]]`,
		`python3 tools/gateway/package.py "${version}" artifacts`,
		`sha256sum --check --strict SHA256SUMS.txt`,
		`"HypoMux-Server-${version}-linux-amd64.tar.gz"`,
		`"HypoMux-Server-${version}-linux-arm64.tar.gz"`,
		`SHA256SUMS.txt > release-files.txt`,
		`404) missing+=(-f "artifacts/${name}")`,
		`files: ${{ steps.github_assets.outputs.files }}`,
		`overwrite_files: false`,
		`cmp --silent "artifacts/${name}" "${destination}"`,
	} {
		if !strings.Contains(release, required) {
			t.Fatalf("missing gateway publication guard %q", required)
		}
	}
	if strings.Count(release, `mapfile -t assets < artifacts/release-files.txt`) != 3 {
		t.Fatal("GitHub, CNB and download verification must share the same release file list")
	}
	_, manifest, ok := strings.Cut(release, "- name: Generate update manifest")
	manifest, _, signed := strings.Cut(manifest, "- name: Sign update manifest")
	if !ok || !signed || strings.Contains(manifest, "HypoMux-Server") ||
		strings.Contains(manifest, "SHA256SUMS") || strings.Contains(manifest, "release-files.txt") {
		t.Fatal("Windows update manifest must only describe the signed installer")
	}
}

func TestReleaseNotesAreTheSingleSourceForReleaseBodiesAndManifest(t *testing.T) {
	notesPath := "../.github/release-notes/v2.5.8.md"
	notes, err := os.ReadFile(notesPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(strings.TrimSpace(string(notes))) == 0 {
		t.Fatal("versioned release notes must not be empty")
	}

	data, err := os.ReadFile("../.github/workflows/build.yml")
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(data)
	for _, required := range []string{
		`release_notes_path=".github/release-notes/${GITHUB_REF_NAME}.md"`,
		`if [[ ! -f "${release_notes_path}" ]]`,
		`if [[ ! -s "${release_notes_path}" ]]`,
		`--rawfile notes "${release_notes_path}"`,
		`notes: $notes`,
		`jq -j '.notes' artifacts/latest.json > artifacts/manifest-notes.md`,
		`cmp --silent "${release_notes_path}" artifacts/manifest-notes.md`,
		`name: HypoMux ${{ github.ref_name }}`,
		`body_path: ${{ steps.release_notes.outputs.path }}`,
		`release_notes_path="${{ steps.release_notes.outputs.path }}"`,
		`--body "${release_body}" --make-latest "${{ steps.version.outputs.make_latest }}"`,
		`cnb --json release get -t "${tag}" | jq -j '.body' > artifacts/cnb-release-notes.md`,
		`cmp --silent "${release_notes_path}" artifacts/cnb-release-notes.md`,
	} {
		if !strings.Contains(workflow, required) {
			t.Fatalf("release notes are not wired to every release consumer: missing %q", required)
		}
	}
	if strings.Contains(workflow, `notes: ""`) {
		t.Fatal("update manifest still publishes empty release notes")
	}
}

func TestCreateReleaseTagSynchronizesCNBIdempotently(t *testing.T) {
	data, err := os.ReadFile("../.github/workflows/create-release-tag.yml")
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(data)
	for _, required := range []string{
		`CNB_TOKEN: ${{ secrets.CNB_TOKEN }}`,
		`username=cnb`,
		`git credential approve`,
		`git remote add cnb https://cnb.cool/Hypostasis-Cat/HypoMux`,
		`github_commit="$(resolve_remote_tag_commit origin)"`,
		`cnb_commit="$(resolve_remote_tag_commit cnb)"`,
		`git push cnb "refs/tags/${RELEASE_TAG}:refs/tags/${RELEASE_TAG}"`,
		`if [[ -z "${github_commit}" ]]`,
		`elif [[ "${github_commit}" != "${expected_commit}" ]]`,
		`elif [[ "${cnb_commit}" != "${expected_commit}" ]]`,
		`"${github_commit}" != "${cnb_commit}"`,
	} {
		if !strings.Contains(workflow, required) {
			t.Fatalf("release tag workflow is missing %q", required)
		}
	}
	for _, forbidden := range []string{
		`https://cnb:${CNB_TOKEN}@`,
		`${CNB_TOKEN}@cnb.cool`,
		`already exists and will not be moved`,
	} {
		if strings.Contains(workflow, forbidden) {
			t.Fatalf("release tag workflow is not safely rerunnable: found %q", forbidden)
		}
	}
}

func TestReleaseTrustSmokeWorkflowIsReadOnly(t *testing.T) {
	data, err := os.ReadFile("../.github/workflows/release-smoke.yml")
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(data)
	for _, required := range []string{
		"    if: github.ref == 'refs/heads/main'\n    environment: release-signing",
		`UPDATE_MANIFEST_ED25519_PRIVATE_KEY: ${{ secrets.RELEASE_MANIFEST_ED25519_PRIVATE_KEY }}`,
		`-verify-public-key "${public_key}"`,
		`git ls-remote "${repository}"`,
		`github_commit`,
		`cnb_commit`,
		`release get -t "${RELEASE_TAG}"`,
		`secrets.CNB_TOKEN`,
		`docker.cnb.cool/looc/git-cnb@sha256:c254172bb9d6025733a0e2991b4a99af8c46aeedcadcb468788ef5a0dc00275c`,
		`refs/heads/${{ steps.version.outputs.channel }}`,
		`https://raw.githubusercontent.com/Hypostasis-Cat/HypoMux/${{ steps.version.outputs.channel }}/latest.json`,
		`https://cnb.cool/Hypostasis-Cat/HypoMux/-/git/raw/${{ steps.version.outputs.channel }}/latest.json`,
		`-verify-only`,
	} {
		if !strings.Contains(workflow, required) {
			t.Fatalf("release trust smoke workflow is missing %q", required)
		}
	}
	for _, forbidden := range []string{
		`asset-upload`,
		`release create`,
		`actions/upload-artifact`,
		`action-gh-release`,
		`git push`,
		`git commit-tree`,
	} {
		if strings.Contains(workflow, forbidden) {
			t.Fatalf("release trust smoke workflow must be read-only: found %q", forbidden)
		}
	}
}

func TestVersionMetadataIsConsistent(t *testing.T) {
	data, err := os.ReadFile("VERSION")
	if err != nil {
		t.Fatal(err)
	}
	v, err := releaseversion.Parse(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	if err := releaseversion.SyncMetadata(".", v, true); err != nil {
		t.Fatal(err)
	}
}

func TestPreviewPublishingIsIsolatedFromStable(t *testing.T) {
	data, err := os.ReadFile("../.github/workflows/build.yml")
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(data)
	if strings.Count(workflow, `prerelease: ${{ steps.version.outputs.prerelease == 'true' }}`) != 2 {
		t.Fatal("both GitHub release paths must explicitly classify prereleases")
	}
	for _, required := range []string{
		`--prerelease=${{ steps.version.outputs.prerelease }}`,
		`--make-latest "${{ steps.version.outputs.make_latest }}"`,
		`channel_ref="refs/heads/${{ steps.version.outputs.channel }}"`,
		`-tag $env:GITHUB_REF_NAME -write -notes`,
		`group: hypomux-release-publish`,
	} {
		if !strings.Contains(workflow, required) {
			t.Fatalf("missing release isolation guard: %s", required)
		}
	}
	prepare := strings.Index(workflow, "- name: Prepare and validate release version")
	build := strings.Index(workflow, "run: ./Verify.ps1 -Scope All")
	if prepare < 0 || build < 0 || prepare >= build {
		t.Fatal("release version must be applied before building/signing")
	}
}

func TestApplicationIdentityAndSingleInstanceAreStable(t *testing.T) {
	mainData, err := os.ReadFile("cmd/hypomux-ui/main.go")
	if err != nil {
		t.Fatal(err)
	}
	configData, err := os.ReadFile("build/config.yml")
	if err != nil {
		t.Fatal(err)
	}
	manifestData, err := os.ReadFile("build/windows/wails.exe.manifest")
	if err != nil {
		t.Fatal(err)
	}
	const applicationID = "io.hypomux.desktop"
	if !strings.Contains(string(mainData), `SingleInstance: &application.SingleInstanceOptions{`) ||
		!strings.Contains(string(mainData), `UniqueID: "`+applicationID+`"`) {
		t.Fatal("desktop entry point is missing the stable single-instance identity")
	}
	if !strings.Contains(string(configData), `productIdentifier: "`+applicationID+`"`) {
		t.Fatal("build configuration does not use the stable product identifier")
	}
	if !strings.Contains(string(manifestData), `name="`+applicationID+`"`) {
		t.Fatal("Windows manifest does not use the stable application identity")
	}
}

// Navigation, chart timing and Wails appearance persistence are exercised
// by the frontend suite. The summary RPC must not request connection details.
func TestFrontendFreshInstallAppearanceDefaults(t *testing.T) {
	mainData, err := os.ReadFile("cmd/hypomux-ui/main.go")
	if err != nil {
		t.Fatal(err)
	}
	mainSource := strings.Join(strings.Fields(string(mainData)), " ")
	// WebView2 must be able to reveal a backdrop later without recreating
	// the window. The initial backdrop and the document still start opaque.
	if !strings.Contains(mainSource, `BackgroundType: wails.WindowBackgroundType()`) ||
		!strings.Contains(mainSource, `BackgroundColour: wails.WindowBackground(bootMode)`) {
		t.Fatal("the native window must use the platform composition mode and boot colour")
	}
	if !strings.Contains(mainSource, `BackdropType: application.None`) {
		t.Fatal("fresh installs still request a native backdrop before appearance settings load")
	}
	presets, err := os.ReadFile("frontend/src/theme/appearance.presets.ts")
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`mode: "light"`, `interfaceStyle: "default"`, `backgroundSource: "system"`} {
		if !strings.Contains(string(presets), field) {
			t.Fatalf("fresh installs should start with an opaque white background, missing %s", field)
		}
	}

	// The frontend suite exercises the live Surface, Card and Modal variants.
	// The desktop package must ship the same version of the controls and styles.
	manifestData, err := os.ReadFile("frontend/package.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		t.Fatal(err)
	}
	if react := manifest.Dependencies["@heroui/react"]; react == "" || react != manifest.Dependencies["@heroui/styles"] {
		t.Fatal("HeroUI React and styles must have matching versions")
	}

	settingsPageData, err := os.ReadFile("frontend/src/pages/preferences/usePreferences.ts")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(settingsPageData), `close_to_tray: true`) {
		t.Fatal("fresh installs should preserve the session when the UI closes")
	}
}

func TestWindowsTaskManagerUsesProductName(t *testing.T) {
	infoData, err := os.ReadFile("build/windows/info.json")
	if err != nil {
		t.Fatal(err)
	}
	mainData, err := os.ReadFile("cmd/hypomux-ui/main.go")
	if err != nil {
		t.Fatal(err)
	}
	for path, source := range map[string]string{
		"build/windows/info.json": string(infoData),
		"cmd/hypomux-ui/main.go":  string(mainData),
	} {
		if !strings.Contains(source, `Description": "HypoMux"`) &&
			!strings.Contains(source, `Description: "HypoMux"`) {
			t.Fatalf("%s does not expose HypoMux as the Windows application description", path)
		}
		if strings.Contains(source, "Multi-link network aggregation desktop client") {
			t.Fatalf("%s still exposes the tagline as the Task Manager application name", path)
		}
	}
	versionData, err := os.ReadFile("VERSION")
	if err != nil {
		t.Fatal(err)
	}
	version, err := releaseversion.Parse(strings.TrimSpace(string(versionData)))
	if err != nil {
		t.Fatal(err)
	}
	var info struct {
		Info map[string]map[string]string `json:"info"`
	}
	if err := json.Unmarshal(infoData, &info); err != nil {
		t.Fatal(err)
	}
	for _, language := range []string{"0000", "0409"} {
		table, ok := info.Info[language]
		if !ok {
			t.Fatalf("Windows version strings are missing language fallback %s", language)
		}
		for _, field := range []string{"FileVersion", "ProductVersion"} {
			if table[field] != version.String() {
				t.Fatalf("Windows %s %s = %q, want %q", language, field, table[field], version.String())
			}
		}
	}
}

func TestCardsUseSharedHoverTreatment(t *testing.T) {
	cssData, err := os.ReadFile("frontend/src/app.css")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cssData), ".network-adapter:hover {") {
		t.Fatal("network adapter hover still changes the card surface fill")
	}

	surfaceData, err := os.ReadFile("frontend/src/components/ui/Surfaces.tsx")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(surfaceData), `<Card`) || !strings.Contains(string(surfaceData), `hm-card`) {
		t.Fatal("shared card component does not opt into the hover glow")
	}
}

func TestDesktopLoadsHeroUIToastOutsidePreview(t *testing.T) {
	center, err := os.ReadFile("frontend/src/components/notifications/AppNotifications.tsx")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(center), `<Toast.Provider`) || !strings.Contains(string(center), `placement={placement}`) {
		t.Fatal("desktop notifications must use the configured HeroUI toast position")
	}
	css, err := os.ReadFile("frontend/src/components/notifications/notifications.css")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(center), `import "./notifications.css"`) || !strings.Contains(string(css), `@heroui/styles/components/toast.css`) {
		t.Fatal("the desktop entry must load toast styles without the development preview")
	}
}
