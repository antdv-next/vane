// Management of external agent access (RFC 0003). It is bound only inside the
// desktop app, and unlike api.ts it must never follow the active remote host:
// the owner would believe they were configuring this machine.
import { AgentAdmin } from "./gen/mygo";
import { inApp } from "./api";
import { isRemoteActive } from "./remote/hosts";

export type {
  AgentAccessPolicy,
  AgentAccessStatus,
  AgentCredentialInfo,
  CreatedAgentCredential,
} from "./gen/mygo";

export function agentAdminAvailable(): boolean {
  return inApp && !isRemoteActive();
}

type Admin = typeof AgentAdmin;

function local<K extends keyof Admin>(method: K): Admin[K] {
  return (async (...args: unknown[]) => {
    if (!agentAdminAvailable()) throw new Error("Agent 接入只能在本机桌面端管理，请先切换回本机");
    return (AgentAdmin[method] as (...a: unknown[]) => Promise<unknown>)(...args);
  }) as unknown as Admin[K];
}

export const agentAdmin: Admin = {
  status: local("status"),
  savePolicy: local("savePolicy"),
  enableRemote: local("enableRemote"),
  createCredential: local("createCredential"),
  revokeCredential: local("revokeCredential"),
  revokeAll: local("revokeAll"),
  confirmReview: local("confirmReview"),
  resetAccess: local("resetAccess"),
};
