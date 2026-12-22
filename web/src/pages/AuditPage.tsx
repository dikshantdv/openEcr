import { useInfiniteQuery } from "@tanstack/react-query";
import { Input, Table, Tooltip } from "antd";
import { Search } from "lucide-react";
import { useState } from "react";
import { Badge } from "../components/Badges";
import { EmptyState } from "../components/Bits";
import { Page, PageHeader } from "../components/PageHeader";
import { get, q, type AuditEntry } from "../lib/api";
import { dateTime, timeAgo } from "../lib/format";

const PAGE = 100;

function actionTone(a: string) {
  if (a.includes("denied") || a.includes("failed")) return "danger" as const;
  if (a.includes("delete") || a.includes("reset")) return "warning" as const;
  if (a === "push" || a.startsWith("settings")) return "info" as const;
  return "neutral" as const;
}

export default function AuditPage() {
  const [draft, setDraft] = useState({ actor: "", action: "", resource: "" });
  const [filter, setFilter] = useState(draft);
  const audit = useInfiniteQuery({
    queryKey: ["audit", filter],
    initialPageParam: 0,
    queryFn: ({ pageParam }) => {
      const p: Record<string, string> = { limit: String(PAGE) };
      for (const [k, v] of Object.entries(filter)) if (v) p[k] = v;
      if (pageParam) p.before = String(pageParam);
      return get<AuditEntry[]>("/audit" + q(p));
    },
    getNextPageParam: (last) => (last.length === PAGE ? last[last.length - 1].id : undefined),
  });
  const rows = audit.data?.pages.flat() ?? [];
  const apply = () => setFilter(draft);
  return (
    <Page>
      <PageHeader title="Audit log" subtitle="Every push, delete, denied pull, sign-in and settings change, with who did it and from where." />
      <div className="mb-4 flex flex-col gap-3 md:flex-row">
        {(["actor", "action", "resource"] as const).map((k) => (
          <Input
            key={k}
            allowClear
            prefix={<Search size={14} className="text-muted" />}
            placeholder={{ actor: "Actor", action: "Action: push, delete, login…", resource: "Resource starts with" }[k]}
            value={draft[k]}
            onChange={(e) => setDraft({ ...draft, [k]: e.target.value })}
            onPressEnter={apply}
            className="md:max-w-[260px]"
          />
        ))}
        <button className="btn-sharp btn-primary" onClick={apply}>
          Filter
        </button>
      </div>
      <div className="surface-card">
        <Table<AuditEntry>
          rowKey="id"
          size="middle"
          loading={audit.isLoading}
          dataSource={rows}
          pagination={false}
          scroll={{ x: "max-content" }}
          locale={{ emptyText: <EmptyState title="Nothing recorded" body="Try a broader filter." /> }}
          columns={[
            {
              title: "When",
              render: (_, e) => (
                <Tooltip title={dateTime(e.at)}>
                  <span className="whitespace-nowrap text-[13px] tnum">{timeAgo(e.at)}</span>
                </Tooltip>
              ),
            },
            { title: "Actor", render: (_, e) => <span className="text-[13px] font-medium">{e.actor}</span> },
            { title: "Action", render: (_, e) => <Badge tone={actionTone(e.action)} text={e.action} outline={actionTone(e.action) === "neutral"} /> },
            { title: "Resource", render: (_, e) => <span className="font-mono text-[12px]">{e.resource}</span> },
            { title: "Detail", render: (_, e) => <span className="text-[12.5px] text-muted">{e.detail}</span> },
            { title: "From", render: (_, e) => <span className="font-mono text-[12px] text-muted">{e.addr}</span> },
          ]}
        />
      </div>
      {audit.hasNextPage && (
        <div className="mt-4 flex justify-center">
          <button className="btn-sharp btn-secondary" onClick={() => void audit.fetchNextPage()} disabled={audit.isFetchingNextPage}>
            {audit.isFetchingNextPage ? "Loading…" : "Load older entries"}
          </button>
        </div>
      )}
    </Page>
  );
}
