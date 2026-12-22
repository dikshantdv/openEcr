import { Select, Switch } from "antd";
import { Plus, X } from "lucide-react";
import { useState } from "react";
import { useProjects } from "../lib/queries";
import { ROLES, roleLabel, type Access } from "../lib/roles";

const roleOptions = ROLES.map((x) => ({ value: x.value, label: x.label }));
const EMPTY: Access = { all_projects: "", projects: {} };

/** Edits a user's project access. Works as an antd Form control (value/onChange). */
export function ProjectAccessEditor({ value = EMPTY, onChange }: { value?: Access; onChange?: (v: Access) => void }) {
  const projects = useProjects();
  const [role, setRole] = useState("developer");
  const all = value.all_projects;
  const entries = Object.entries(value.projects).sort(([a], [b]) => a.localeCompare(b));
  const free = (projects.data ?? []).filter((p) => !(p.name in value.projects));
  const setProjects = (next: Record<string, string>) => onChange?.({ ...value, projects: next });

  return (
    <div className="space-y-3">
      <div className="flex items-center gap-3 border border-solid border-line px-3 py-2.5">
        <Switch size="small" checked={!!all} onChange={(on) => onChange?.({ ...value, all_projects: on ? "guest" : "" })} aria-label="All projects" />
        <div className="min-w-0 flex-1">
          <div className="text-[13px] font-medium text-ink">All projects</div>
          <div className="text-[12px] text-muted">Every project, including ones created later</div>
        </div>
        {all && <Select size="small" value={all} style={{ width: 140 }} onChange={(r) => onChange?.({ ...value, all_projects: r })} options={roleOptions} />}
      </div>

      <div>
        <div className="mb-1.5 text-[12px] font-medium uppercase tracking-wide text-muted">{all ? "Higher role in specific projects (optional)" : "Specific projects"}</div>
        {!projects.isLoading && !projects.data?.length ? (
          <p className="m-0 text-[13px] text-muted">No projects yet.{all ? "" : " Create one under Projects first, or use All projects."}</p>
        ) : (
          <div className="space-y-2">
            {entries.length > 0 && (
              <div className="border border-solid border-line">
                {entries.map(([name, r], i) => (
                  <div key={name} className={`flex items-center gap-3 px-3 py-2 ${i ? "border-0 border-t border-solid border-line-hair" : ""}`}>
                    <span className="code-pill">{name}</span>
                    <span className="flex-1" />
                    <Select size="small" value={r} style={{ width: 140 }} onChange={(nr) => setProjects({ ...value.projects, [name]: nr })} options={roleOptions} />
                    <button
                      type="button"
                      className="btn-sharp btn-ghost btn-sm"
                      aria-label={`Remove from ${name}`}
                      onClick={() => {
                        const next = { ...value.projects };
                        delete next[name];
                        setProjects(next);
                      }}
                    >
                      <X size={14} />
                    </button>
                  </div>
                ))}
              </div>
            )}
            {free.length > 0 && (
              <div className="flex gap-2">
                <Select
                  className="flex-1"
                  placeholder={
                    <span className="inline-flex items-center gap-1.5">
                      <Plus size={13} /> Add to a project
                    </span>
                  }
                  value={null}
                  loading={projects.isLoading}
                  showSearch
                  onChange={(name: string) => setProjects({ ...value.projects, [name]: role })}
                  options={free.map((p) => ({ value: p.name, label: p.kind === "proxy" ? `${p.name} (pull-through cache)` : p.name }))}
                />
                <Select style={{ width: 140 }} value={role} onChange={setRole} options={roleOptions} />
              </div>
            )}
          </div>
        )}
      </div>
      {all && <p className="m-0 text-[12px] text-muted">In each project they get the higher of {roleLabel(all).toLowerCase()} and any role set for that project.</p>}
      <p className="m-0 text-[12px] text-muted">{ROLES.map((r) => `${r.label}: ${r.help.toLowerCase()}`).join(" · ")}</p>
    </div>
  );
}
