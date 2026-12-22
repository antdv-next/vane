import { describe, expect, it } from "vitest";
import {
  allSpaceInstancesBot,
  allSpaceInstancesId,
  groupSpaceInstances,
  numberedSpaceBots,
  spaceActorLabel,
  spaceInstancesOf,
} from "./spaceInstances";

const main = { botId: "fe", botName: "前端" };
const second = { botId: "fe", botName: "前端", workerId: "fe~2", instanceName: "前端 #2" };
const tenth = { botId: "fe", botName: "前端", workerId: "fe~10", instanceName: "前端 #10" };
const qa = { botId: "qa", botName: "测试" };

describe("space instances", () => {
  it("numbers only members that have parallel instances", () => {
    const none = numberedSpaceBots([main, qa]);
    expect(spaceActorLabel(main, none)).toBe("前端");
    const numbered = numberedSpaceBots([main, qa], [second]);
    expect([main, second, qa].map((r) => spaceActorLabel(r, numbered))).toEqual(["前端 #1", "前端 #2", "测试"]);
    expect(spaceActorLabel({ botId: "fe", botName: "前端", workerId: "fe~3" }, numbered)).toBe("前端 #3");
  });

  it("groups rows by member in slot order", () => {
    const groups = groupSpaceInstances([tenth, main, qa, second]);
    expect(groups.map((g) => [g.botId, g.main, g.instances.length])).toEqual([["fe", main, 3], ["qa", qa, 1]]);
    expect(groups[0].instances).toEqual([main, second, tenth]);
  });

  it("still lists instances that only exist in past runs", () => {
    expect(spaceInstancesOf("fe", [main, qa], [second, second, main, tenth])).toEqual([main, second, tenth]);
  });

  it("tells the all-instances id from an instance id", () => {
    expect(allSpaceInstancesBot(allSpaceInstancesId("fe"))).toBe("fe");
    expect(allSpaceInstancesBot("fe~2")).toBeNull();
    expect(allSpaceInstancesBot("fe")).toBeNull();
  });
});
