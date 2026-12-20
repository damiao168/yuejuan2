import { createPendingLogoutMarker } from "@edugrade/auth-client";

export const { hasPendingLogout, rememberPendingLogout } = createPendingLogoutMarker("edugrade.student.logout-pending");
