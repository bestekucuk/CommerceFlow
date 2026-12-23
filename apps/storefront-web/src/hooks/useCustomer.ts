import { useQuery } from "@tanstack/react-query";
import { customerKey, getOrRegisterCustomer } from "../services/api/customerApi";
import { useAuth } from "./useAuth";

/**
 * The signed-in customer's profile and address book from customer-service. Disabled for guests,
 * so guest browsing and checkout never call the customer API. No retries: callers that only
 * want a convenience (checkout prefill) must not wait on a customer-service that is down.
 */
export function useCustomer() {
  const auth = useAuth();
  const sub = auth.status === "authenticated" ? auth.user?.sub : undefined;
  return useQuery({
    queryKey: customerKey(sub),
    enabled: sub !== undefined,
    queryFn: getOrRegisterCustomer,
    retry: false,
    staleTime: 30_000,
  });
}
