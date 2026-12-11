// Bootstrap only the fresh database owned by integration/run.py. No mail is sent.
const fs = require("fs");
const { sequelize } = require("/opt/outline/build/server/storage/database");
const { Team, User, ApiKey, Document, Revision } = require("/opt/outline/build/server/models");

async function seed() {
  await sequelize.authenticate();
  if (await Team.count()) {
    throw new Error("refusing to seed a nonempty installation");
  }
  const team = await Team.create({ name: "Go client live test", subdomain: "go-client-live" });
  const user = async (name, role) => User.create({
    teamId: team.id, name, role, email: `${role}@example.invalid`,
    lastActiveAt: new Date(), lastSignedInAt: new Date(),
  });
  const admin = await user("Test Admin", "admin");
  const member = await user("Test Member", "member");
  const key = await ApiKey.create({ name: "Test Admin", userId: admin.id });
  const memberKey = await ApiKey.create({ name: "Test Member", userId: member.id });
  const config = {
    OUTLINE_URL: "http://outline:3000", OUTLINE_TOKEN: key.value,
    OUTLINE_TEST_MEMBER_TOKEN: memberKey.value, OUTLINE_TEST_APP_TOKEN: admin.getSessionToken(),
    OUTLINE_TEST_WORKSPACE_ID: team.id,
    INTEGRATION_TESTS: "1", INTEGRATION_TESTS_WRITE: "1", INTEGRATION_TESTS_DISPOSABLE: "1",
  };
  if (process.env.FILE_STORAGE === "s3") {
    config.OUTLINE_TEST_STORAGE_ORIGIN = "http://store:9000";
  }
  async function api(operation, body) {
    const response = await fetch(`${config.OUTLINE_URL}/api/${operation}`, {
      method: "POST",
      headers: { Authorization: `Bearer ${key.value}`, "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
    if (!response.ok) {
      throw new Error(`${operation}: HTTP ${response.status}`);
    }
    return (await response.json()).data;
  }
  const collection = await api("collections.create", { name: "Read fixtures" });
  config.OUTLINE_TEST_COLLECTION_ID = collection.id;
  const document = await api("documents.create", {
    title: "Immutable read fixture", text: "Saved original fixture.",
    collectionId: collection.id, publish: true,
  });
  config.OUTLINE_DOCUMENT_ID = document.id;
  await Revision.buildFromDocument(await Document.findByPk(document.id)).save();
  fs.writeFileSync("/tmp/live.env", Object.entries(config).map(([k, v]) => `${k}=${v}\n`).join(""), { mode: 0o600 });
  await sequelize.close();
}

seed().then(() => process.exit(0)).catch(() => {
  // Database validation failures can contain row values. Never log credentials.
  console.error("Test workspace bootstrap failed");
  process.exit(1);
});
