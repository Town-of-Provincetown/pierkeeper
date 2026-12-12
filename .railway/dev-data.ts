import { bucket, defineRailway, image, preserve, project, service, volume } from "railway/iac";

// Separate ownership keeps the web plan away from data. Apply only in an empty dev environment.
export const partial = "dev-data";

export default defineRailway((ctx) => {
  if (!ctx.isEnvironment("dev")) throw new Error("Dev data only");
  const disk = volume("pierkeeper-dev-data", { forkFromBaseEnvironment: false });
  const database = service("harbor-db", {
    source: image("postgis/postgis:16-3.4"),
    deploy: { sleepApplication: false, restartPolicyType: "ON_FAILURE" },
    env: {
      PGDATA: "/var/lib/postgresql/data/pgdata",
      POSTGRES_DB: "pierkeeper_dev",
      POSTGRES_USER: "postgres",
      POSTGRES_PASSWORD: preserve(),
    },
    volumeMounts: { "/var/lib/postgresql/data": disk },
  });
  return project("pierkeeper", { resources: [database, disk, bucket("pierkeeper-dev-files")] });
});
