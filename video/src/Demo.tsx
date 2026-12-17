import React from "react";
import { AbsoluteFill, Sequence, interpolate, useCurrentFrame } from "remotion";

const mono = "ui-monospace, SFMono-Regular, Menlo, monospace";
const sans = "-apple-system, BlinkMacSystemFont, 'Segoe UI', sans-serif";
const c = { bg: "#0d1117", panel: "#161b22", border: "#30363d", text: "#e6edf3", dim: "#8b949e", green: "#3fb950", red: "#f85149", blue: "#58a6ff", purple: "#bc8cff" };
const clamp = { extrapolateLeft: "clamp", extrapolateRight: "clamp" } as const;

const Appear: React.FC<{ at?: number; children: React.ReactNode }> = ({ at = 0, children }) => {
  const f = useCurrentFrame();
  return (
    <div style={{ opacity: interpolate(f, [at, at + 10], [0, 1], clamp), transform: `translateY(${interpolate(f, [at, at + 10], [12, 0], clamp)}px)` }}>
      {children}
    </div>
  );
};

const Scene: React.FC<{ length: number; title: React.ReactNode; children?: React.ReactNode }> = ({ length, title, children }) => {
  const f = useCurrentFrame();
  return (
    <AbsoluteFill style={{ alignItems: "center", justifyContent: "center", gap: 42, color: c.text, fontFamily: sans, opacity: interpolate(f, [length - 8, length], [1, 0], clamp) }}>
      <Appear><div style={{ fontSize: 46, fontWeight: 650, textAlign: "center" }}>{title}</div></Appear>
      {children}
    </AbsoluteFill>
  );
};

type Line = { at: number; text: string; cmd?: boolean; color?: string };
const Terminal: React.FC<{ lines: Line[] }> = ({ lines }) => {
  const f = useCurrentFrame();
  return (
    <div style={{ width: 1040, background: c.panel, border: `1px solid ${c.border}`, borderRadius: 14, overflow: "hidden" }}>
      <div style={{ display: "flex", gap: 9, padding: 16, borderBottom: `1px solid ${c.border}` }}>
        {["#ff5f57", "#febc2e", "#28c840"].map((x) => <div key={x} style={{ width: 13, height: 13, borderRadius: 9, background: x }} />)}
      </div>
      <div style={{ padding: "24px 30px", fontFamily: mono, fontSize: 25, lineHeight: 1.75, whiteSpace: "pre" }}>
        {lines.map((l, i) => {
          const shown = l.cmd ? l.text.slice(0, Math.max(0, Math.floor((f - l.at) * 1.2))) : l.text;
          return (
            <div key={i} style={{ opacity: f >= l.at ? 1 : 0, color: l.color ?? c.text, minHeight: 44 }}>
              {l.cmd && <span style={{ color: c.green }}>$ </span>}{shown}
            </div>
          );
        })}
      </div>
    </div>
  );
};

const Browser: React.FC<{ url: string; label: string; color: string; at: number }> = ({ url, label, color, at }) => (
  <Appear at={at}>
    <div style={{ width: 590, background: c.panel, border: `1px solid ${c.border}`, borderRadius: 14, overflow: "hidden" }}>
      <div style={{ margin: 12, padding: "10px 14px", background: c.bg, borderRadius: 8, fontFamily: mono, fontSize: 18, color: c.dim }}>{url}</div>
      <div style={{ height: 250, display: "flex", flexDirection: "column", alignItems: "center", justifyContent: "center", gap: 16, borderTop: `3px solid ${color}` }}>
        <div style={{ fontSize: 50, fontWeight: 700, color }}>{label}</div>
        <div style={{ fontSize: 22, color: c.dim }}>own code · own containers · own volumes</div>
      </div>
    </div>
  </Appear>
);

const scenes = [
  { length: 110, el: (l: number) => (
    <Scene length={l} title={<>Two branches. One Docker.</>}>
      <Terminal lines={[
        { at: 15, cmd: true, text: "git worktree add ../myapp-auth feature-auth" },
        { at: 55, cmd: true, text: "docker compose up" },
        { at: 78, color: c.red, text: "Error: Bind for 0.0.0.0:3000 failed: port is already allocated" },
      ]} />
    </Scene>) },
  { length: 150, el: (l: number) => (
    <Scene length={l} title={<>Set up <span style={{ color: c.purple }}>poker</span> once</>}>
      <Terminal lines={[
        { at: 15, cmd: true, text: "poker init" },
        { at: 36, color: c.dim, text: "wrote poker.yaml" },
        { at: 56, color: c.blue, text: "  web       →  its own URL per branch" },
        { at: 72, color: c.blue, text: "  postgres  →  its own copy per branch" },
        { at: 88, color: c.blue, text: "  redis     →  shared" },
      ]} />
    </Scene>) },
  { length: 130, el: (l: number) => (
    <Scene length={l} title="Then every branch is one command">
      <Terminal lines={[
        { at: 15, cmd: true, text: "poker add feature-auth" },
        { at: 42, color: c.dim, text: "→ creating worktree ../myapp-feature-auth" },
        { at: 58, color: c.dim, text: "→ starting shared services" },
        { at: 74, color: c.dim, text: "→ starting feature-auth" },
        { at: 92, color: c.blue, text: "  http://feature-auth.myapp.poker.localhost" },
      ]} />
    </Scene>) },
  { length: 140, el: (l: number) => (
    <Scene length={l} title="Every branch gets its own URL">
      <div style={{ display: "flex", gap: 32 }}>
        <Browser at={12} url="myapp.poker.localhost" label="main" color={c.green} />
        <Browser at={30} url="feature-auth.myapp.poker.localhost" label="feature-auth" color={c.purple} />
      </div>
      <Appear at={65}><div style={{ fontSize: 27, color: c.dim }}>Running side by side. One Postgres for all of them.</div></Appear>
    </Scene>) },
  { length: 150, el: (l: number) => (
    <Scene length={l} title="And its own database">
      <Terminal lines={[
        { at: 15, cmd: true, text: "# run a migration on feature-auth" },
        { at: 48, color: c.dim, text: 'feature-auth  connects to "myapp"  →  myapp_feature_auth' },
        { at: 70, color: c.dim, text: 'main          connects to "myapp"  →  myapp' },
        { at: 98, color: c.green, text: "✓ main's data untouched. No config changes." },
      ]} />
    </Scene>) },
  { length: 120, el: (l: number) => (
    <Scene length={l} title="Done with the branch?">
      <Terminal lines={[
        { at: 15, cmd: true, text: "poker rm feature-auth" },
        { at: 43, color: c.dim, text: "→ removing containers, volumes and forked database" },
        { at: 61, color: c.dim, text: "→ removing worktree ../myapp-feature-auth" },
        { at: 80, color: c.green, text: "✓ branch kept, shared data untouched" },
      ]} />
    </Scene>) },
  { length: 100, el: (l: number) => (
    <Scene length={l + 30} title={<span style={{ fontSize: 110, color: c.purple }}>poker</span>}>
      <Appear at={15}><div style={{ fontSize: 40 }}><span style={{ fontFamily: mono }}>git worktree</span>, for Docker</div></Appear>
      <Appear at={35}><div style={{ fontSize: 25, color: c.dim }}>Own code, own URL, own database</div></Appear>
    </Scene>) },
];

export const DURATION = scenes.reduce((n, s) => n + s.length, 0);

export const Demo = () => {
  let from = 0;
  return (
    <AbsoluteFill style={{ background: c.bg }}>
      {scenes.map((s, i) => {
        const start = from;
        from += s.length;
        return <Sequence key={i} from={start} durationInFrames={s.length}>{s.el(s.length)}</Sequence>;
      })}
    </AbsoluteFill>
  );
};
