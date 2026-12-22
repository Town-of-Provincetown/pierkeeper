import assert from "node:assert/strict";
import test from "node:test";
import plan from "../.railway/railway.ts";

function web(env) {
  return plan({isEnvironment: name => name === env}).resources[0];
}
for (const [env, branch] of Object.entries({production:"production", staging:"staging", dev:"development"})) {
  test(env, () => {
    const config = web(env);
    assert.equal(config.source.branch, branch);
    assert.equal(config.source.checkSuites, false);
    assert.equal(config.build.dockerfilePath, "backend/Dockerfile");
    assert.deepEqual(config.deploy.preDeployCommand, ["/migrate"]);
    assert.equal(config.source.repo, "Town-of-Provincetown/pierkeeper");
    assert.equal(config.deploy.healthcheckPath, "/api/v1/health");
    assert.deepEqual(config.variables.SITE_ACCESS_SHA256, {type: "preserve"});
    assert.deepEqual(config.variables.DEV_ACCESS_CODE, {type: "preserve"});
    assert.deepEqual(config.variables.GITHUB_SYNC_DISABLED,
      env === "dev" ? {type: "literal", value: "true"} : {type: "preserve"});
  });
}
test("never overwrite previews or map a typo to production", () => {
  for (const env of ["pr-123", "prod", ""]) assert.throws(() => web(env), /permanent/);
});
