//! deja as a Zed context server.
//!
//! deja indexes the session files that other coding agents on the same machine
//! already wrote — Claude Code, Codex, Cursor, opencode and more — and answers
//! from them over MCP. This extension starts `deja mcp` for Zed's agent panel.
//!
//! A context server cannot look at $PATH — the extension API hands it a
//! project, and only a worktree can answer `which`. So the binary comes from
//! the `binary` setting when one is given, and otherwise from the project's
//! own GitHub releases, downloaded into the extension's directory.

use schemars::JsonSchema;
use serde::Deserialize;
use zed::settings::ContextServerSettings;
use zed_extension_api::{
    self as zed, Architecture, Command, ContextServerConfiguration, ContextServerId,
    DownloadedFileType, GithubReleaseOptions, Os, Project, Result,
};

const REPOSITORY: &str = "vshulcz/deja-vu";
const BINARY: &str = "deja";

#[derive(Debug, Default, Deserialize, JsonSchema)]
struct DejaSettings {
    /// Path to an installed deja binary. Leave it unset and the extension
    /// downloads a release build of its own.
    binary: Option<String>,
}

struct DejaExtension {
    cached_binary_path: Option<String>,
}

impl DejaExtension {
    /// The binary Zed should run: the configured one if the user named it,
    /// then the copy this extension downloaded earlier, and only then a fresh
    /// download of the current release. An already-installed deja is reachable
    /// only through the `binary` setting — see the note in this function.
    fn binary_path(&mut self, project: &Project) -> Result<String> {
        let settings = ContextServerSettings::for_project("deja-context-server", project)
            .ok()
            .and_then(|settings| settings.settings)
            .map(parse_settings)
            .unwrap_or_default();

        if let Some(path) = settings.binary {
            return Ok(path);
        }

        if let Some(path) = self.cached_binary_path.clone() {
            return Ok(path);
        }

        // An installed deja would be the one the user keeps current with `deja
        // update` or their package manager, and it used to be described here as
        // winning over anything this extension downloaded. It does not: an
        // extension runs as wasm, and the paths below are outside anything the
        // host preopens for it, so the stat fails whatever is on disk.
        //
        // Measured on the same target the extension is built for
        // (`wasm32-wasip1`): with no preopened directories every candidate
        // comes back `NotFound` (WASI errno 44) while a run with the filesystem
        // preopened finds both an 11 MB `/opt/homebrew/bin/deja` and an 18 MB
        // `~/.local/bin/deja` (#3392). The call stays because it costs one
        // failed stat and starts working the day a host grants access; what is
        // gone is the claim that it is how an installed deja gets used. The
        // mechanism that reaches the host is the `binary` setting, and the
        // install instructions say so.
        if let Some(path) = installed_binary() {
            self.cached_binary_path = Some(path.clone());
            return Ok(path);
        }

        // And the way that works inside the sandbox: ask the host to run deja
        // rather than asking the filesystem where it is. See deja_on_path.
        if let Some(name) = deja_on_path() {
            self.cached_binary_path = Some(name.clone());
            return Ok(name);
        }

        // A copy from an earlier session is worth more than a fresh one: asking
        // GitHub for the latest release is a network round trip, and it happens
        // inside the window Zed gives the server to answer `initialize`. Sixty
        // seconds is generous for a handshake and thin for a download.
        //
        // Left alone, though, that copy is the one this user runs forever. So
        // once a week the check is allowed to happen, and every failure inside
        // it falls back to what is already on disk: a stale deja answers, an
        // unreachable GitHub does not.
        if let Some(path) = downloaded_binary() {
            if !due_for_check() {
                self.cached_binary_path = Some(path.clone());
                return Ok(path);
            }
            record_check();
            match self.download_release() {
                Ok(fresh) => {
                    self.cached_binary_path = Some(fresh.clone());
                    return Ok(fresh);
                }
                Err(_) => {
                    self.cached_binary_path = Some(path.clone());
                    return Ok(path);
                }
            }
        }

        self.download_release()
    }

    /// Fetch the current release and unpack it beside the older ones.
    fn download_release(&mut self) -> Result<String> {
        // This is the one place an offline or firewalled machine gives up, so
        // the message has to say what to do rather than repeat the transport
        // error.
        let release = zed::latest_github_release(
            REPOSITORY,
            GithubReleaseOptions {
                require_assets: true,
                pre_release: false,
            },
        )
        .map_err(|error| {
            format!(
                "no deja binary was found and the release could not be fetched ({error}). \
                 Install deja — curl -fsSL \
                 https://raw.githubusercontent.com/vshulcz/deja-vu/main/install.sh | sh, or \
                 brew install deja-vu — and it will be used from there"
            )
        })?;

        let (os, arch) = zed::current_platform();
        // Release archives are named deja-vu_<version>_<os>_<arch>, with the
        // version carrying no leading v.
        let version = release.version.trim_start_matches('v');
        let Some(asset) = release_asset(os, arch, version) else {
            return Err(
                "deja publishes no release build for this platform, so it has to be built \
                 from source: go install github.com/vshulcz/deja-vu/cmd/deja@latest, then \
                 set the \"binary\" setting to the path it lands in"
                    .to_string(),
            );
        };
        let asset_name = asset.name;
        let file_type = asset.file_type;
        let asset = release
            .assets
            .into_iter()
            .find(|asset| asset.name == asset_name)
            .ok_or_else(|| format!("no asset named {asset_name} in the deja-vu release"))?;

        let version_dir = format!("deja-{version}");
        let binary_path = if os == Os::Windows {
            format!("{version_dir}/{BINARY}.exe")
        } else {
            format!("{version_dir}/{BINARY}")
        };

        zed::download_file(&asset.download_url, &version_dir, file_type)
            .map_err(|error| format!("downloading {asset_name} failed: {error}"))?;
        zed::make_file_executable(&binary_path)
            .map_err(|error| format!("{binary_path} is not executable: {error}"))?;

        self.cached_binary_path = Some(binary_path.clone());
        Ok(binary_path)
    }
}

const CHECK_MARKER: &str = ".last-release-check";
const CHECK_EVERY: u64 = 60 * 60 * 24 * 7;

/// Whether a week has passed since the last time the release was looked up.
/// An unreadable or unwritable marker means yes: a check that costs one request
/// is cheaper than a user pinned to an old binary forever.
fn due_for_check() -> bool {
    let marker = std::fs::read_to_string(CHECK_MARKER).ok();
    check_due(marker.as_deref(), now_seconds)
}

fn record_check() {
    if let Some(now) = now_seconds() {
        let _ = std::fs::write(CHECK_MARKER, now.to_string());
    }
}

fn now_seconds() -> Option<u64> {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .ok()
        .map(|since| since.as_secs())
}

/// deja as installed by the user, if it sits in one of the places the install
/// script, Homebrew and `go install` put it.
fn installed_binary() -> Option<String> {
    let os = zed::current_platform().0;
    candidate_binaries(os, &|name| std::env::var(name).ok())
        .into_iter()
        .find(|path| std::fs::metadata(path).is_ok())
}

/// The places an installed deja may sit, most specific first. `env` looks up an
/// environment variable; candidates whose variable is unset or empty are left out.
fn candidate_binaries(os: Os, env: &dyn Fn(&str) -> Option<String>) -> Vec<String> {
    let var = |name: &str| env(name).filter(|v| !v.is_empty());
    let mut out = Vec::new();
    if os == Os::Windows {
        if let Some(local) = var("LOCALAPPDATA") {
            out.push(format!("{local}\\deja\\bin\\deja.exe"));
            out.push(format!("{local}\\Programs\\deja\\deja.exe"));
            out.push(format!("{local}\\Microsoft\\WinGet\\Links\\deja.exe"));
        }
        if let Some(scoop) = var("SCOOP") {
            out.push(format!("{scoop}\\shims\\deja.exe"));
        }
        if let Some(profile) = var("USERPROFILE") {
            out.push(format!("{profile}\\scoop\\shims\\deja.exe"));
            out.push(format!("{profile}\\.local\\bin\\deja.exe"));
            out.push(format!("{profile}\\.cargo\\bin\\deja.exe"));
            out.push(format!("{profile}\\go\\bin\\deja.exe"));
        }
        return out;
    }
    let home = var("HOME");
    if let Some(home) = &home {
        out.push(format!("{home}/.local/bin/deja"));
    }
    out.push("/opt/homebrew/bin/deja".to_string());
    out.push("/usr/local/bin/deja".to_string());
    out.push("/home/linuxbrew/.linuxbrew/bin/deja".to_string());
    if let Some(home) = &home {
        out.push(format!("{home}/go/bin/deja"));
        out.push(format!("{home}/.cargo/bin/deja"));
    }
    out
}

/// `deja` if the host can run it, which is the one question that matters.
///
/// `installed_binary` below asks the filesystem, and inside the wasm sandbox an
/// extension runs in it cannot: measured on the same target this is built for,
/// every absolute candidate comes back `NotFound` (WASI errno 44) with no
/// preopened directories, while a run with the filesystem preopened finds both
/// an 11 MB `/opt/homebrew/bin/deja` and an 18 MB `~/.local/bin/deja` (#3392).
/// So a user who already has deja was given an 11 MB download of it.
///
/// This asks differently. `zed::process::Command` runs on the host, not in the
/// sandbox — the slash command has used it all along — so running `deja
/// --version` answers whether the host can launch `deja`, by the same mechanism
/// Zed will use to launch the server. Nothing is inferred: if the probe
/// succeeds, the bare name works.
///
/// A false negative is the safe direction and the likely one: the command
/// inherits whatever environment the host hands an extension, so a PATH that
/// does not carry deja means a download, which is exactly today's behaviour.
fn deja_on_path() -> Option<String> {
    let output = zed::process::Command::new("deja")
        .args(vec!["--version".to_string()])
        .output()
        .ok()?;
    if output.status == Some(0) {
        return Some("deja".to_string());
    }
    None
}

/// The newest `deja-<version>/deja` this extension downloaded before, if any.
fn downloaded_binary() -> Option<String> {
    let name = if zed::current_platform().0 == Os::Windows {
        "deja.exe"
    } else {
        "deja"
    };
    let dirs: Vec<String> = std::fs::read_dir(".")
        .ok()?
        .flatten()
        .filter_map(|entry| {
            let dir = entry.file_name().to_string_lossy().into_owned();
            if !dir.starts_with("deja-") {
                return None;
            }
            std::fs::metadata(format!("{dir}/{name}")).ok().map(|_| dir)
        })
        .collect();
    newest_version_dir(dirs).map(|dir| format!("{dir}/{name}"))
}

/// The release archive this platform downloads.
#[derive(Debug, PartialEq, Eq)]
struct ReleaseAsset {
    name: String,
    file_type: DownloadedFileType,
}

/// The release asset for a platform, or `None` when none is published.
/// Archives are named `deja-vu_<version>_<os>_<arch>.<ext>`.
fn release_asset(os: Os, arch: Architecture, version: &str) -> Option<ReleaseAsset> {
    let (platform, extension, file_type) = match (os, arch) {
        (Os::Mac, Architecture::Aarch64) => ("darwin_arm64", "tar.gz", DownloadedFileType::GzipTar),
        (Os::Mac, Architecture::X8664) => ("darwin_amd64", "tar.gz", DownloadedFileType::GzipTar),
        (Os::Linux, Architecture::Aarch64) => {
            ("linux_arm64", "tar.gz", DownloadedFileType::GzipTar)
        }
        (Os::Linux, Architecture::X8664) => ("linux_amd64", "tar.gz", DownloadedFileType::GzipTar),
        (Os::Windows, Architecture::Aarch64) => ("windows_arm64", "zip", DownloadedFileType::Zip),
        (Os::Windows, Architecture::X8664) => ("windows_amd64", "zip", DownloadedFileType::Zip),
        _ => return None,
    };
    Some(ReleaseAsset {
        name: format!("deja-vu_{version}_{platform}.{extension}"),
        file_type,
    })
}

/// Whether the weekly check is due, given the marker file's contents (if it
/// could be read) and a clock, which is only read when the marker is valid.
/// Anything unreadable counts as due.
fn check_due(marker: Option<&str>, now: impl FnOnce() -> Option<u64>) -> bool {
    let Some(then) = marker.and_then(|text| text.trim().parse::<u64>().ok()) else {
        return true;
    };
    now().is_none_or(|now| now.saturating_sub(then) >= CHECK_EVERY)
}

/// One dot-separated pre-release identifier (SemVer 2.0.0 §11): numeric ones
/// compare as integers and sort below alphanumeric ones.
#[derive(Debug, PartialEq, Eq, PartialOrd, Ord)]
enum Identifier {
    Numeric(u64),
    Alphanumeric(String),
}

/// A parsed `deja-<version>` directory name, ordered oldest to newest.
/// Names that do not parse sort below every name that does.
#[derive(Debug, PartialEq, Eq, PartialOrd, Ord)]
enum DirVersion {
    Unparsed,
    Parsed {
        core: [u64; 3],
        /// A pre-release (`-rc.1`) is older than the release it precedes.
        release: bool,
        /// Compared identifier by identifier; with equal leading identifiers
        /// the longer list is newer.
        pre: Vec<Identifier>,
    },
}

fn parse_dir_version(dir: &str) -> DirVersion {
    parse_semver(dir).unwrap_or(DirVersion::Unparsed)
}

fn parse_semver(dir: &str) -> Option<DirVersion> {
    let version = dir.strip_prefix("deja-")?;
    let version = version.strip_prefix('v').unwrap_or(version);
    // Build metadata does not take part in precedence.
    let version = match version.split_once('+') {
        Some((_, "")) => return None,
        Some((version, _)) => version,
        None => version,
    };
    let (core, pre) = match version.split_once('-') {
        Some((core, pre)) => (core, Some(pre)),
        None => (version, None),
    };
    let mut parts = core.split('.').map(numeric);
    let core = [parts.next()??, parts.next()??, parts.next()??];
    if parts.next().is_some() {
        return None;
    }
    let pre = match pre {
        None => Vec::new(),
        Some(pre) => pre
            .split('.')
            .map(|id| match numeric(id) {
                Some(n) => Some(Identifier::Numeric(n)),
                None if !id.is_empty()
                    && id.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'-')
                    && !id.bytes().all(|b| b.is_ascii_digit()) =>
                {
                    Some(Identifier::Alphanumeric(id.to_string()))
                }
                None => None,
            })
            .collect::<Option<Vec<_>>>()?,
    };
    Some(DirVersion::Parsed {
        core,
        release: pre.is_empty(),
        pre,
    })
}

/// A number made of ASCII digits only, without a leading zero.
fn numeric(part: &str) -> Option<u64> {
    if part.is_empty() || !part.bytes().all(|b| b.is_ascii_digit()) {
        return None;
    }
    if part.len() > 1 && part.starts_with('0') {
        return None;
    }
    part.parse().ok()
}

/// The newest of the `deja-<version>` directory names, by SemVer precedence
/// (0.25.5 is newer than 0.9.9). Names that do not parse lose to any that do,
/// and are compared as plain strings among themselves, as are equal versions.
fn newest_version_dir(dirs: Vec<String>) -> Option<String> {
    dirs.into_iter()
        // Ties compare "<dir>/" as the old full-path sort did.
        .map(|dir| (parse_dir_version(&dir), format!("{dir}/"), dir))
        .max()
        .map(|(_, _, dir)| dir)
}

/// The settings the user gave the server; anything malformed means defaults.
fn parse_settings(value: zed::serde_json::Value) -> DejaSettings {
    let mut settings: DejaSettings = zed::serde_json::from_value(value).unwrap_or_default();
    settings.binary = settings
        .binary
        .map(|b| b.trim().to_string())
        .filter(|b| !b.is_empty());
    settings
}

impl zed::Extension for DejaExtension {
    fn new() -> Self {
        Self {
            cached_binary_path: None,
        }
    }

    fn context_server_command(
        &mut self,
        _context_server_id: &ContextServerId,
        project: &Project,
    ) -> Result<Command> {
        Ok(Command {
            command: self.binary_path(project)?,
            args: vec!["mcp".into()],
            env: vec![],
        })
    }

    fn context_server_configuration(
        &mut self,
        _context_server_id: &ContextServerId,
        _project: &Project,
    ) -> Result<Option<ContextServerConfiguration>> {
        let installation_instructions =
            include_str!("../configuration/installation_instructions.md").to_string();
        let settings_schema = zed::serde_json::to_string(&schemars::schema_for!(DejaSettings))
            .map_err(|e| e.to_string())?;

        Ok(Some(ContextServerConfiguration {
            installation_instructions,
            default_settings: "{}".into(),
            settings_schema,
        }))
    }
}

zed::register_extension!(DejaExtension);

#[cfg(test)]
mod tests {
    use super::*;

    fn lookup<'a>(pairs: &'a [(&'a str, &'a str)]) -> impl Fn(&str) -> Option<String> + 'a {
        move |name| {
            pairs
                .iter()
                .find(|(k, _)| *k == name)
                .map(|(_, v)| v.to_string())
        }
    }

    #[test]
    fn blank_binary_setting_is_ignored() {
        use zed::serde_json::json;
        assert_eq!(parse_settings(json!({"binary": ""})).binary, None);
        assert_eq!(parse_settings(json!({"binary": "  \t"})).binary, None);
        assert_eq!(
            parse_settings(json!({"binary": " /x/deja "}))
                .binary
                .as_deref(),
            Some("/x/deja")
        );
    }

    #[test]
    fn windows_candidates() {
        let env = [
            ("LOCALAPPDATA", "C:\\L"),
            ("SCOOP", "D:\\S"),
            ("USERPROFILE", "C:\\U"),
        ];
        assert_eq!(
            candidate_binaries(Os::Windows, &lookup(&env)),
            [
                "C:\\L\\deja\\bin\\deja.exe",
                "C:\\L\\Programs\\deja\\deja.exe",
                "C:\\L\\Microsoft\\WinGet\\Links\\deja.exe",
                "D:\\S\\shims\\deja.exe",
                "C:\\U\\scoop\\shims\\deja.exe",
                "C:\\U\\.local\\bin\\deja.exe",
                "C:\\U\\.cargo\\bin\\deja.exe",
                "C:\\U\\go\\bin\\deja.exe",
            ]
        );
        assert!(candidate_binaries(Os::Windows, &lookup(&[])).is_empty());
    }

    #[test]
    fn unix_candidates() {
        let env = [("HOME", "/h")];
        let got = candidate_binaries(Os::Linux, &lookup(&env));
        assert_eq!(got.first().map(String::as_str), Some("/h/.local/bin/deja"));
        assert!(got.contains(&"/h/.cargo/bin/deja".to_string()));
        assert!(got.contains(&"/home/linuxbrew/.linuxbrew/bin/deja".to_string()));
        let got = candidate_binaries(Os::Mac, &lookup(&[]));
        assert!(got.contains(&"/opt/homebrew/bin/deja".to_string()));
        assert!(!got.iter().any(|p| p.contains(".cargo")));
    }

    fn dirs(names: &[&str]) -> Vec<String> {
        names.iter().map(|n| n.to_string()).collect()
    }

    #[test]
    fn newest_dir_compares_versions_numerically() {
        // Lexicographic order puts deja-0.9.9 last.
        let found = dirs(&["deja-0.9.9", "deja-0.25.5", "deja-0.10.0"]);
        assert_eq!(newest_version_dir(found).as_deref(), Some("deja-0.25.5"));
    }

    #[test]
    fn newest_dir_handles_odd_names() {
        assert_eq!(newest_version_dir(vec![]), None);
        let found = dirs(&["deja-latest", "deja-1.2.3", "deja-", "deja-9.x"]);
        assert_eq!(newest_version_dir(found).as_deref(), Some("deja-1.2.3"));
        // With nothing parseable the old string order still applies.
        let found = dirs(&["deja-a", "deja-b"]);
        assert_eq!(newest_version_dir(found).as_deref(), Some("deja-b"));
    }

    #[test]
    fn prerelease_is_older_than_release() {
        let found = dirs(&["deja-1.0.0", "deja-1.0.0-rc.1", "deja-0.9.0"]);
        assert_eq!(newest_version_dir(found).as_deref(), Some("deja-1.0.0"));
    }

    #[test]
    fn prerelease_identifiers_follow_semver() {
        let newest = |names: &[&str]| newest_version_dir(dirs(names));
        // Numeric identifiers compare as integers, not text.
        let found = ["deja-1.0.0-rc.9", "deja-1.0.0-rc.10", "deja-1.0.0-rc.2"];
        assert_eq!(newest(&found).as_deref(), Some("deja-1.0.0-rc.10"));
        // Numeric < alphanumeric; more identifiers win a tie.
        let found = ["deja-1.0.0-1", "deja-1.0.0-alpha", "deja-1.0.0-alpha.1"];
        assert_eq!(newest(&found).as_deref(), Some("deja-1.0.0-alpha.1"));
    }

    #[test]
    fn invalid_versions_are_unparsed() {
        for name in [
            "deja-0.010.0",
            "deja-1.0.0-",
            "deja-1.0.0-rc..1",
            "deja-1.0",
            "deja-1.0.0+",
        ] {
            assert_eq!(parse_dir_version(name), DirVersion::Unparsed, "{name}");
        }
        let found = dirs(&["deja-0.010.0", "deja-0.9.0"]);
        assert_eq!(newest_version_dir(found).as_deref(), Some("deja-0.9.0"));
    }

    #[test]
    fn prefix_v_and_build_metadata_are_ignored() {
        assert_eq!(
            parse_dir_version("deja-v1.2.3+b5"),
            parse_dir_version("deja-1.2.3")
        );
        assert_eq!(parse_dir_version("deja-vv1.2.3"), DirVersion::Unparsed);
    }

    #[test]
    fn release_asset_maps_every_platform() {
        use DownloadedFileType::{GzipTar, Zip};
        let cases = [
            (
                Os::Mac,
                Architecture::Aarch64,
                "darwin_arm64.tar.gz",
                GzipTar,
            ),
            (Os::Mac, Architecture::X8664, "darwin_amd64.tar.gz", GzipTar),
            (
                Os::Linux,
                Architecture::Aarch64,
                "linux_arm64.tar.gz",
                GzipTar,
            ),
            (
                Os::Linux,
                Architecture::X8664,
                "linux_amd64.tar.gz",
                GzipTar,
            ),
            (Os::Windows, Architecture::Aarch64, "windows_arm64.zip", Zip),
            (Os::Windows, Architecture::X8664, "windows_amd64.zip", Zip),
        ];
        for (os, arch, tail, file_type) in cases {
            let asset = release_asset(os, arch, "0.25.5").expect("published platform");
            assert_eq!(asset.name, format!("deja-vu_0.25.5_{tail}"));
            assert_eq!(asset.file_type, file_type);
        }
        assert_eq!(release_asset(Os::Linux, Architecture::X86, "1.0.0"), None);
    }

    #[test]
    fn check_due_follows_the_weekly_marker() {
        let then = 1_000_000;
        assert!(!check_due(Some("1000000\n"), || Some(
            then + CHECK_EVERY - 1
        )));
        assert!(check_due(Some("1000000"), || Some(then + CHECK_EVERY)));
        // A clock that went backwards is not due.
        assert!(!check_due(Some("1000000"), || Some(then - 5)));
        // Missing, garbled or clockless all mean check; the clock is only
        // read when there is a valid marker to compare it with.
        let no_clock = || -> Option<u64> { panic!("clock read without a marker") };
        assert!(check_due(None, no_clock));
        assert!(check_due(Some("yesterday"), no_clock));
        assert!(check_due(Some("1000000"), || None));
    }

    #[test]
    fn parse_settings_reads_binary_or_defaults() {
        let value = zed::serde_json::json!({ "binary": "/opt/homebrew/bin/deja" });
        assert_eq!(
            parse_settings(value).binary.as_deref(),
            Some("/opt/homebrew/bin/deja")
        );
        assert_eq!(parse_settings(zed::serde_json::json!({})).binary, None);
        assert_eq!(
            parse_settings(zed::serde_json::json!({ "binary": 3 })).binary,
            None
        );
    }
}
