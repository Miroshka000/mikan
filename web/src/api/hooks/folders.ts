// What the users are sorted and described by: the folders, the custom fields and the templates
// of new clients.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap, type Schemas } from "../client";
import { qk } from "./keys";

/** enabled false: nothing is asked (a picker that does not offer folders). */
export function useFolders(enabled = true) {
  return useQuery({ queryKey: qk.folders, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/folders", { signal })), enabled });
}

/**
 * A folder's change, the folders read again with it; `users` false: it moves no user (a new
 * folder, its name, colour or place: the rows show folders by the folders' list), and the
 * users' views, every page of every list among them, are not asked again.
 */
export function useFolderMutation<TArgs, TResult>(fn: (args: TArgs) => Promise<TResult>, opts: { users?: boolean } = {}) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.folders });
      if (opts.users !== false) void qc.invalidateQueries({ queryKey: qk.users });
    },
  });
}

export function useCustomFields() {
  return useQuery({ queryKey: qk.customFields, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/custom-fields", { signal })) });
}

/**
 * A field's change, the fields read again with it; one that takes values off the users and the
 * nodes (a field deleted) asks them again too. `values` false: a new field, its name or place:
 * the cards show the fields by the fields' list.
 */
export function useCustomFieldMutation<TArgs, TResult>(fn: (args: TArgs) => Promise<TResult>, opts: { values?: boolean } = {}) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.customFields });
      if (opts.values === false) return;
      void qc.invalidateQueries({ queryKey: qk.users });
      void qc.invalidateQueries({ queryKey: qk.nodes });
    },
  });
}

export const customFieldActions = {
  create: (body: Schemas["CreateCustomFieldInputBody"]) => unwrap(api.POST("/api/v1/custom-fields", { body })),
  update: ({ id, body }: { id: number; body: Schemas["PatchCustomFieldInputBody"] }) => unwrap(api.PATCH("/api/v1/custom-fields/{id}", { params: { path: { id } }, body })),
  remove: (id: number) => unwrap(api.DELETE("/api/v1/custom-fields/{id}", { params: { path: { id } } })),
  order: (body: Schemas["OrderCustomFieldsInputBody"]) => unwrap(api.PUT("/api/v1/custom-fields/order", { body })),
};

export const folderActions = {
  create: (body: Schemas["CreateFolderInputBody"]) => unwrap(api.POST("/api/v1/folders", { body })),
  update: ({ id, body }: { id: number; body: Schemas["PatchFolderInputBody"] }) => unwrap(api.PATCH("/api/v1/folders/{id}", { params: { path: { id } }, body })),
  remove: (id: number) => unwrap(api.DELETE("/api/v1/folders/{id}", { params: { path: { id } } })),
  order: (ids: number[]) => unwrap(api.PUT("/api/v1/folders/order", { body: { ids } })),
};

/** The templates of clients: what a new client gets over its tariff, a batch's names. */
export function useUserTemplates() {
  return useQuery({ queryKey: qk.userTemplates, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/user-templates", { signal })) });
}

export function useUserTemplateMutation<TArgs, TResult>(fn: (args: TArgs) => Promise<TResult>) {
  const qc = useQueryClient();
  return useMutation({ mutationFn: fn, onSettled: () => void qc.invalidateQueries({ queryKey: qk.userTemplates }) });
}

export const userTemplateActions = {
  create: (body: Schemas["UserTemplateBody"]) => unwrap(api.POST("/api/v1/user-templates", { body })),
  update: ({ id, body }: { id: number; body: Schemas["UserTemplateBody"] }) => unwrap(api.PUT("/api/v1/user-templates/{id}", { params: { path: { id } }, body })),
  remove: (id: number) => unwrap(api.DELETE("/api/v1/user-templates/{id}", { params: { path: { id } } })),
};
