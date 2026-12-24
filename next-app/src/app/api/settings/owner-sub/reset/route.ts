// POST /api/settings/owner-sub/reset：手動清除 owner_sub 鎖定（需 CSRF）。
import { getEnv } from "@/server/env";
import { runOwnerSubResetRoute } from "@/server/utils/settings-routes.js";

export const dynamic = "force-dynamic";

export async function POST(request: Request): Promise<Response> {
  return runOwnerSubResetRoute({ request, env: await getEnv() });
}
