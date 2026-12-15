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
    assert.equal(config.source.repo, "Town-of-Provincetown/pierkeeper");
    assert.equal(config.source.checkSuites, false);
    assert.equal(config.deploy.sleepApplication, false);
    assert.equal(config.deploy.drainingSeconds, 30);
    assert.equal(config.deploy.healthcheckPath, "/api/v1/health");
    assert.deepEqual(config.variables.GITHUB_SYNC_DISABLED,
      env === "dev" ? {type: "literal", value: "true"} : {type: "preserve"});
  });
}
test("never overwrite previews or map a typo to production", () => {
  for (const env of ["pr-123", "prod", ""]) assert.throws(() => web(env), /permanent/);
});

import dataPlan from "../.railway/dev-data.ts";

test("only dev gets a new empty PostGIS volume and bucket", () => {
  const planFor = env => dataPlan({isEnvironment: name => name === env});
  for (const other of ["staging", "production", "pr-7", "development"]) {
    assert.throws(() => planFor(other), /Dev data only/);
  }
  const [db, disk, bucket] = planFor("dev").resources;
  assert.equal(db.source.image, "postgis/postgis:16-3.4");
  assert.equal(db.variables.POSTGRES_DB.value, "pierkeeper_dev");
  assert.equal(db.deploy.sleepApplication, false);
  assert.equal(disk.config.forkFromBaseEnvironment, false);
  assert.equal(db.volumeAttachments[disk.name].mountPath, "/var/lib/postgresql/data");
  assert.equal(bucket.name, "pierkeeper-dev-files");
});
