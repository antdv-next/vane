import { beforeEach, describe, expect, it, vi } from "vitest";

const env = vi.hoisted(() => ({ inApp: true, remote: false, calls: [] as unknown[][] }));
vi.mock("./api", () => ({
  get inApp() {
    return env.inApp;
  },
}));
vi.mock("./remote/hosts", () => ({ isRemoteActive: () => env.remote }));
vi.mock("mygo-runtime", () => ({
  bind: (name: string) => async (...args: unknown[]) => {
    env.calls.push([name, ...args]);
    return {};
  },
  event: () => ({}),
}));
import { agentAdmin, agentAdminAvailable } from "./agentAdmin";

beforeEach(() => {
  env.inApp = true;
  env.remote = false;
  env.calls = [];
});

describe("agentAdmin", () => {
  it("calls the local desktop binding", async () => {
    await agentAdmin.createCredential("ci", 5);
    expect(env.calls).toEqual([["AgentAdmin.CreateCredential", "ci", 5]]);
  });

  it.each([
    ["while controlling a remote host", true, true],
    ["in a browser", false, false],
  ])("refuses every call %s", async (_name, inApp, remote) => {
    env.inApp = inApp;
    env.remote = remote;
    expect(agentAdminAvailable()).toBe(false);
    for (const call of Object.values(agentAdmin)) {
      await expect((call as () => Promise<unknown>)()).rejects.toThrow("本机");
    }
    expect(env.calls).toEqual([]);
  });
});
