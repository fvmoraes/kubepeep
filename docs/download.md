# Download, installation and removal

Find available versions on [GitHub Releases](https://github.com/fvmoraes/kubepeep/releases).
The [release workflow](../.github/workflows/release.yml) builds the packages
below. Latest links are convenient for discovery; use an explicit release tag
and checksums from that same release for reproducible installation.

## Packages

| Platform | Architecture | Desktop package |
| --- | --- | --- |
| Windows | x86_64 | [Setup EXE](https://github.com/fvmoraes/kubepeep/releases/latest/download/kubepeep-windows-amd64-setup.exe) |
| Linux | x86_64 | [DEB](https://github.com/fvmoraes/kubepeep/releases/latest/download/kubepeep-linux-amd64.deb), [RPM](https://github.com/fvmoraes/kubepeep/releases/latest/download/kubepeep-linux-amd64.rpm) |
| Linux | ARM64 | [DEB](https://github.com/fvmoraes/kubepeep/releases/latest/download/kubepeep-linux-arm64.deb), [RPM](https://github.com/fvmoraes/kubepeep/releases/latest/download/kubepeep-linux-arm64.rpm) |
| macOS | Intel | [DMG](https://github.com/fvmoraes/kubepeep/releases/latest/download/kubepeep-darwin-amd64.dmg) |
| macOS | Apple Silicon | [DMG](https://github.com/fvmoraes/kubepeep/releases/latest/download/kubepeep-darwin-arm64.dmg) |

Linux packages install `/usr/bin/kubepeep`, the desktop entry and icons, and
declare GTK 3/WebKit2GTK 4.1 runtime dependencies. Windows setup embeds the
WebView2 bootstrapper. macOS DMGs contain `kubePeep.app` and an **Applications**
shortcut beside it. Open the DMG, drag the app onto **Applications**, then eject
the disk image and launch KubePeep from Applications. Desktop library and build details are in
[desktop-build.md](guides/desktop-build.md).

CLI archives use `kubePeep` (`kubePeep.exe` on Windows):

| Platform | Asset name |
| --- | --- |
| Linux AMD64 / ARM64 | `kubepeep-linux-amd64.tar.gz` / `kubepeep-linux-arm64.tar.gz` |
| macOS Intel / Apple Silicon | `kubepeep-darwin-amd64.tar.gz` / `kubepeep-darwin-arm64.tar.gz` |
| Windows AMD64 | `kubepeep-windows-amd64.zip` |

Windows ARM64 is not in the current publication matrix. A successful
cross-build does not imply a published or natively validated package.

## Scripted installation

Select an existing release version. Current tags have no `v` prefix.
The installer scripts belong to the source tree; the release workflow does
not publish them as downloadable assets. Use a reviewed checkout of this
repository containing the chosen release tag. The examples resolve that tag
to its full commit ID and extract the script from that fixed revision, without
changing your checkout. Do not substitute `main` or `latest` for the release tag.

The scripts install into `~/.local/bin/kubePeep` on Unix or
`%LOCALAPPDATA%\Programs\kubePeep\kubePeep.exe` on Windows, without administrator
privileges. They download the matching archive, require SHA-256 and validate
the candidate before installation.

Linux or macOS:

```sh
version=0.2.2 # replace with the chosen existing release
release_commit=$(git rev-parse --verify "refs/tags/${version}^{commit}") || exit 1
installer_dir=$(mktemp -d "${TMPDIR:-/tmp}/kubepeep-install.XXXXXX") || exit 1
installer="$installer_dir/install.sh"
git show "${release_commit}:install.sh" > "$installer" || exit 1
printf 'Installer: %s\nSource commit: %s\n' "$installer" "$release_commit"
sh "$installer" --version "$version"
```

PowerShell:

```powershell
$Version = '0.2.2' # replace with the chosen existing release
$ReleaseCommit = git rev-parse --verify "refs/tags/$Version^{commit}"
if ($LASTEXITCODE -ne 0) { throw 'The chosen release tag is not available in this checkout.' }
$ScriptContent = git show "${ReleaseCommit}:install.ps1"
if ($LASTEXITCODE -ne 0) { throw 'The chosen revision does not contain the installer.' }
$InstallerDirectory = Join-Path ([IO.Path]::GetTempPath()) ("kubepeep-install-" + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $InstallerDirectory -ErrorAction Stop | Out-Null
$Installer = Join-Path $InstallerDirectory 'install.ps1'
Set-Content -LiteralPath $Installer -Value $ScriptContent -Encoding UTF8
Write-Output "Installer: $Installer`nSource commit: $ReleaseCommit"
& $Installer -Version $Version
```

Keep the printed script path and source commit for removal. The variables
above remain available in the same shell; in a later session, set `installer`
or `$Installer` to that saved path. If the temporary file has been removed,
extract the script again from the same reviewed commit before uninstalling.

## Verification and naming

Each release publishes `checksums.txt` and an SPDX SBOM. Download checksums
from the same immutable tag as the chosen asset, then verify the selected
filename and digest before running it. For example, in a directory containing
only the chosen release files:

```sh
sha256sum --ignore-missing -c checksums.txt
```

The command must report `OK` for the asset being installed. The checksum
checks integrity against the release manifest; it is not a code signature.

Assets have fixed names within each release, such as
`kubepeep-linux-amd64.deb`. Desktop installers also have versioned aliases,
such as `kubepeep-0.2.2-linux-amd64.deb`. Their download paths are
`/releases/download/<version>/<asset>`; `/releases/latest/download/<asset>`
is a moving link and is not a version pin.

### Verifying a test CLI archive

The manual **CLI provenance pilot** runs on the default branch of
`fvmoraes/kubepeep`. It cross-compiles amd64 test archives for Linux, Windows
and macOS. Running it records attestations on GitHub and stores temporary
Actions artifacts for seven days. It creates no release or tag. These archives
are for verification only. Desktop signatures and notarization are separate.

Use a recent GitHub CLI with `gh attestation verify` and `trusted-root`.
On a trusted connected machine, review the workflow and obtain its full
40-character commit from the reviewed source history independently of the
download. Download `pilot-<os>` and `bundle-<os>` from the same successful
run and extract both into an empty directory. Prepare the trust roots separately:

```sh
gh attestation trusted-root > root.jsonl
```

For offline use, transfer the reviewed verification script, CLI and trusted
roots through a trusted channel. Refresh roots before disconnecting. In the
extracted directory, set `EXPECTED_COMMIT` to the reviewed commit and run:

```sh
sha256sum -c checksums.txt
sh /trusted/scripts/release/verify-pilot.sh pilot-linux-amd64.tar.gz \
  bundle.json "$EXPECTED_COMMIT" root.jsonl
```

Use `pilot-windows-amd64.zip` or `pilot-darwin-amd64.tar.gz` for the other
targets. Require both checks to pass. The verifier requires GitHub-hosted
runners, the exact repository, `.github/workflows/provenance-pilot.yml` and
the expected source digest. The attestation covers the archive; the SPDX
inventory is supplemental. If verification fails, discard the test files and
keep the previously verified installation. To roll back the pilot, disable
the manual workflow. Existing releases, startup and the updater are unchanged.

## Update and removal

For scripted CLI installations, stop the web service and choose the target:

```sh
kubePeep stop
kubePeep update --version X.Y.Z
```

Update validates the checksum and candidate version, then replaces the binary
with rollback on failure. On Windows, replacement finishes after the running
update process exits. For system packages or app bundles, use the corresponding
package installer. Local data is preserved.

The script uninstallers remove their binary and owned PATH entry:

```sh
sh "$installer" --uninstall
```

```powershell
& $Installer -Uninstall
```

Deleting local data requires both purge and confirmation flags:

```sh
sh "$installer" --uninstall --purge-data --confirm-purge
```

```powershell
& $Installer -Uninstall -PurgeData -ConfirmPurge
```

Purge is restricted to the canonical KubePeep data root. It never removes
kubeconfig files. System packages should be removed through their package
manager; the script uninstallers only own scripted installations.
