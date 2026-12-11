import { Action, ActionPanel, Detail, Icon, List, openExtensionPreferences, showToast, Toast, getPreferenceValues } from "@raycast/api";
import React, { useEffect, useState } from "react";
import {
  copyWithPbcopy,
  DejaSessionHit,
  formatDejaError,
  loadSessions,
  openProjectFolder,
  parseShowJSON,
  quoteConversationMarkdown,
  resolveResume,
  runDeja,
  runInTerminalApp,
} from "./lib/deja";
import { locateDeja } from "./lib/locate";

function SessionDetail({ bin, hit }: { bin: string; hit: DejaSessionHit }) {
  const [md, setMd] = useState<string>("Loading session…");
  useEffect(() => {
    let cancelled = false;
    const args = ["show", hit.id, "--json", "--limit", "200"];
    if (hit.harness) args.push("--harness", hit.harness);
    runDeja(bin, args)
      .then((out) => {
        if (!cancelled) setMd(quoteConversationMarkdown(parseShowJSON(out)));
      })
      .catch((err) => {
        if (!cancelled) setMd(`Failed to load session: ${formatDejaError(err)}`);
      });
    return () => {
      cancelled = true;
    };
  }, [bin, hit.id, hit.harness]);
  return <Detail markdown={md} />;
}

export function SessionActions({ bin, hit }: { bin: string; hit: DejaSessionHit }) {
  return (
    <ActionPanel>
      <Action.Push title="Show Session" icon={Icon.Eye} target={<SessionDetail bin={bin} hit={hit} />} />
      <Action
        title="Resume in Terminal"
        icon={Icon.Terminal}
        onAction={async () => {
          try {
            const { command } = await resolveResume(bin, hit);
            await runInTerminalApp(command);
          } catch (e) {
            await showToast({ style: Toast.Style.Failure, title: "Cannot resume session", message: formatDejaError(e) });
          }
        }}
      />
      <Action.CopyToClipboard title="Copy Session ID" content={hit.id} />
      <Action
        title="Copy Resume Command"
        icon={Icon.Clipboard}
        onAction={async () => {
          try {
            const { command } = await resolveResume(bin, hit);
            await copyWithPbcopy(command);
            await showToast({ style: Toast.Style.Success, title: "Copied resume command" });
          } catch (e) {
            await showToast({ style: Toast.Style.Failure, title: "Cannot copy resume command", message: formatDejaError(e) });
          }
        }}
      />
      <Action
        title="Open Project Folder"
        icon={Icon.Folder}
        onAction={async () => {
          try {
            const { cwd } = await resolveResume(bin, hit);
            if (!cwd) throw new Error("No project folder path available for this session");
            await openProjectFolder(cwd);
          } catch (e) {
            await showToast({ style: Toast.Style.Failure, title: "Cannot open project folder", message: formatDejaError(e) });
          }
        }}
      />
    </ActionPanel>
  );
}

export default function SearchSessionsCommand() {
  const prefs = getPreferenceValues<{ dejaPath?: string }>();
  const bin = locateDeja(prefs.dejaPath);
  const [query, setQuery] = useState("");
  const [strictHits, setStrictHits] = useState<DejaSessionHit[]>([]);
  const [nearestHits, setNearestHits] = useState<DejaSessionHit[]>([]);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    if (!bin) {
      setLoading(false);
      return;
    }
    let cancelled = false;
    setLoading(true);
    const q = query.trim();
    loadSessions(bin, q)
      .then((env) => {
        if (!cancelled) {
          setStrictHits(env.strictHits);
          setNearestHits(env.nearestHits);
        }
      })
      .catch((err) => {
        if (!cancelled) {
          setStrictHits([]);
          setNearestHits([]);
          void showToast({
            style: Toast.Style.Failure,
            title: q ? "Search failed" : "Failed to load recent sessions",
            message: formatDejaError(err),
          });
        }
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [bin, query]);

  if (!bin) {
    return (
      <List>
        <List.EmptyView
          title="deja binary not found"
          description="Install deja-vu with Homebrew (brew install deja-vu) or set its path in Extension Preferences."
          actions={
            <ActionPanel>
              <Action.CopyToClipboard title="Copy Homebrew Install Command" content="brew install deja-vu && deja install --auto" />
              <Action title="Open Extension Preferences" onAction={openExtensionPreferences} />
            </ActionPanel>
          }
        />
      </List>
    );
  }

  return (
    <List isLoading={loading} onSearchTextChange={setQuery} searchBarPlaceholder="Search across Claude Code, Codex, Cursor, OpenCode…" throttle>
      <List.Section title={query.trim() ? "Matching Sessions" : "Recent Sessions"}>
        {strictHits.map((hit) => (
          <List.Item
            key={`${hit.harness}:${hit.id}`}
            title={hit.title || hit.snippet || hit.id}
            subtitle={hit.project}
            accessories={[{ tag: hit.harness }, { text: hit.updated || hit.started || "" }]}
            actions={<SessionActions bin={bin} hit={hit} />}
          />
        ))}
      </List.Section>
      {nearestHits.length > 0 && (
        <List.Section title="Nearest Sessions (Relevance)">
          {nearestHits.map((hit) => (
            <List.Item
              key={`near:${hit.harness}:${hit.id}`}
              title={hit.title || hit.snippet || hit.id}
              subtitle={hit.project}
              accessories={[{ tag: hit.harness }, { text: hit.updated || hit.started || "" }]}
              actions={<SessionActions bin={bin} hit={hit} />}
            />
          ))}
        </List.Section>
      )}
    </List>
  );
}
