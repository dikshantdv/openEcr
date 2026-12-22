import { useMutation, useQuery, useQueryClient, type QueryKey } from "@tanstack/react-query";
import { App } from "antd";
import { api, errorText, get, q, type Job, type Overview, type Project, type Section, type Settings } from "./api";

export const useGet = <T,>(key: QueryKey, path: string, enabled = true, refetchInterval?: number) =>
  useQuery({ queryKey: key, queryFn: () => get<T>(path), enabled, refetchInterval });

/**
 * A mutation with the app's feedback: a toast on success, the API's message on failure,
 * and the listed queries refreshed afterwards.
 */
export function useAct<A = void, R = unknown>(fn: (arg: A) => Promise<R>, opts: { ok?: string | ((r: R, a: A) => string); invalidate?: QueryKey[]; onDone?: (r: R, a: A) => void } = {}) {
  const { message } = App.useApp();
  const client = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSuccess: (r, a) => {
      const text = typeof opts.ok === "function" ? opts.ok(r, a) : opts.ok;
      if (text) message.success(text);
      opts.invalidate?.forEach((k) => void client.invalidateQueries({ queryKey: k }));
      opts.onDone?.(r, a);
    },
    onError: (err) => message.error(errorText(err)),
  });
}

export const useProjects = () => useGet<Project[]>(["projects"], "/projects");
export const useOverview = () => useGet<Overview>(["stats"], "/stats", true, 30_000);
export const useJobs = (kind: "gc" | "retention", poll = false) => useGet<Job[]>(["jobs", kind], `/${kind}/runs`, true, poll ? 4000 : undefined);
export const useSettings = () => useGet<Settings>(["settings"], "/settings");
export const tagsPath = (repo: string) => "/repositories/tags" + q({ repo });

/** Saves one settings section; the response is the whole settings view. */
export function useSaveSettings(section: Section, ok = "Settings saved") {
  const client = useQueryClient();
  return useAct((body: unknown) => api<Settings>("PUT", `/settings/${section}`, body), {
    ok,
    invalidate: [["config"], ["stats"]],
    onDone: (s) => client.setQueryData(["settings"], s),
  });
}

export function useResetSettings(section: Section) {
  const client = useQueryClient();
  return useAct(() => api<Settings>("DELETE", `/settings/${section}`), {
    ok: "Back to the environment values",
    invalidate: [["config"], ["stats"]],
    onDone: (s) => client.setQueryData(["settings"], s),
  });
}
