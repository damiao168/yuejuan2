import { useQuery } from "@tanstack/react-query";
import { assertBusinessCommandSession, type BusinessCommandSession } from "../api/businessCommand";
import { getOcrAvailability } from "../api/system";
import { useBusinessCommandSession } from "./useBusinessCommandSession";

// 队列统计属于当前会话。即便是同一账号重登，也不复用上一代会话的结果。
const availabilityKey = (session: BusinessCommandSession) => ["ocr-availability", session.scope, session.generation] as const;

export function useOcrAvailability() {
  const session = useBusinessCommandSession();
  return useQuery({
    queryKey: availabilityKey(session),
    enabled: Boolean(session.scope),
    queryFn: async ({ signal }) => {
      assertBusinessCommandSession(session);
      const { worker } = await getOcrAvailability(signal);
      assertBusinessCommandSession(session);
      return worker;
    },
    gcTime: 0,
    retry: false,
    refetchInterval: 30_000,
    refetchIntervalInBackground: true
  });
}
