// The problem reports mikan's own apps (Mikan, Kabosu) send from a subscription: the list on
// the client's card, one report whole with the app's logs, and how the panel takes them.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap, type Schemas } from "./client";

export type AppReportItem = Schemas["AppReportItem"];
export type AppReportView = Schemas["AppReportView"];
export type AppReportSettings = Schemas["AppReportSettings"];
export type UserAppReports = Schemas["UserAppReportsOutputBody"];

/** How many of a client's reports the card lists: the newest. */
const USER_REPORTS = 20;

export const appReportKey = {
  // Under the users: an edit of the client (a device renamed or unbound) reads the lists again.
  lists: ["users", "app-reports"] as const,
  user: (id: number) => ["users", "app-reports", id] as const,
  one: (id: number) => ["app-reports", id] as const,
  settings: ["app-report-settings"] as const,
};

/** A client's reports, the newest first, and how many days they are kept (0: the apps send none). */
export function useUserAppReports(userId: number) {
  return useQuery({
    queryKey: appReportKey.user(userId),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/users/{id}/app-reports", { params: { path: { id: userId }, query: { limit: USER_REPORTS } }, signal })),
  });
}

/**
 * One report whole, with the app's logs; null asks for none. The panel marks it seen as it
 * answers, so the lists are read again: the report is no longer new there.
 */
export function useAppReport(id: number | null) {
  const qc = useQueryClient();
  return useQuery({
    queryKey: appReportKey.one(id ?? 0),
    queryFn: async ({ signal }) => {
      const report = await unwrap(api.GET("/api/v1/app-reports/{id}", { params: { path: { id: id! } }, signal }));
      void qc.invalidateQueries({ queryKey: appReportKey.lists });
      return report;
    },
    enabled: id !== null,
    // What a report says never changes once it is kept: opening it again asks nothing.
    staleTime: Infinity,
  });
}

/** Deletes a report: it leaves the lists at once, and they are read again. */
export function useDeleteAppReport() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => unwrap(api.DELETE("/api/v1/app-reports/{id}", { params: { path: { id } } })),
    onSuccess: (_, id) => {
      qc.setQueriesData<UserAppReports>({ queryKey: appReportKey.lists }, (list) => list && { ...list, items: list.items.filter((r) => r.id !== id) });
    },
    onSettled: () => void qc.invalidateQueries({ queryKey: appReportKey.lists }),
  });
}

/** How long reports are kept and whether the admin is told of each. */
export function useAppReportSettings() {
  return useQuery({
    queryKey: appReportKey.settings,
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/settings/app-reports", { signal })),
  });
}

/** Saves both settings at once; the cards' lists say the new retention. */
export function useSaveAppReportSettings() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: AppReportSettings) => unwrap(api.PUT("/api/v1/settings/app-reports", { body })),
    // A read of the old settings still on its way must not land over the saved ones.
    onMutate: () => qc.cancelQueries({ queryKey: appReportKey.settings }),
    onSuccess: (saved) => {
      qc.setQueryData(appReportKey.settings, saved);
      void qc.invalidateQueries({ queryKey: appReportKey.lists });
    },
  });
}
