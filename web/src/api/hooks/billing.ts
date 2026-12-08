// What is sold: the tariffs, the payment settings, the pools, the traffic packages and the promo
// codes.
import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { nextOffset } from "../../lib/paging";
import { api, unwrap, type Schemas } from "../client";
import { qk } from "./keys";

/** enabled false: nothing is asked (a picker that does not offer tariffs). */
export function useTariffs(enabled = true) {
  return useQuery({ queryKey: qk.tariffs, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/tariffs", { signal })), enabled });
}

/** Payment settings: also whether selling is on, which shows Payments in the menu. */
export function usePaymentSettings() {
  return useQuery({ queryKey: qk.paymentSettings, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/payments/settings", { signal })) });
}

export function usePools() {
  return useQuery({ queryKey: qk.pools, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/pools", { signal })) });
}

export function usePackages() {
  return useQuery({ queryKey: qk.packages, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/packages", { signal })) });
}

/** Promo codes and their history are what the API's schema says they are. */
export type PromoCode = Schemas["PromoCodeView"];
export type PromoRedemption = Schemas["PromoRedemptionView"];
type PromoBody = Schemas["PromoBody"];

// The promo lists come a page at a time, the next one by its offset ("show more").
const PROMO_PAGE = 100;

export function usePromocodes() {
  return useInfiniteQuery({
    queryKey: [...qk.promocodes, "list"],
    initialPageParam: 0,
    queryFn: ({ pageParam, signal }) => unwrap(api.GET("/api/v1/promocodes", { params: { query: { limit: PROMO_PAGE, offset: pageParam } }, signal })),
    getNextPageParam: nextOffset,
  });
}

/** The activations, newest first; q is searched on the server (a part of the code, a client's id). */
export function usePromoRedemptions(q: string) {
  return useInfiniteQuery({
    queryKey: [...qk.promocodeRedemptions, q],
    initialPageParam: 0,
    queryFn: ({ pageParam, signal }) =>
      unwrap(api.GET("/api/v1/promocodes/redemptions", { params: { query: { limit: PROMO_PAGE, offset: pageParam, q: q || undefined } }, signal })),
    getNextPageParam: nextOffset,
    placeholderData: keepPreviousData,
  });
}

export function usePromoMutations() {
  const queryClient = useQueryClient();
  // The codes and their activations, both under qk.promocodes: one call, as a second one on the
  // activations would call off the read of them the first had started and start it again.
  const refresh = () => queryClient.invalidateQueries({ queryKey: qk.promocodes });
  const create = useMutation({
    mutationFn: (body: PromoBody) => unwrap(api.POST("/api/v1/promocodes", { body })),
    onSuccess: refresh,
  });
  const update = useMutation({
    mutationFn: ({ id, body }: { id: number; body: PromoBody }) => unwrap(api.PUT("/api/v1/promocodes/{id}", { params: { path: { id } }, body })),
    onSuccess: refresh,
  });
  const toggle = useMutation({
    mutationFn: ({ id, enabled }: { id: number; enabled: boolean }) => unwrap(api.POST("/api/v1/promocodes/{id}/enabled", { params: { path: { id } }, body: { enabled } })),
    onSuccess: refresh,
  });
  return { create, update, toggle };
}

export const promoActions = {
  remove: (id: number) => unwrap(api.DELETE("/api/v1/promocodes/{id}", { params: { path: { id } } })),
};

/**
 * A pool changed or went: everything that shows pools is asked again - the tariffs' limits
 * in it, the protocols that belong to it and the packages bought into it.
 */
export function invalidatePoolRelated(qc: QueryClient) {
  for (const key of [qk.pools, qk.tariffs, qk.inbounds, qk.packages]) void qc.invalidateQueries({ queryKey: key });
}
