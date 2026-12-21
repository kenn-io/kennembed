import { expect, test } from "bun:test";
import { sample } from "./src/sample";

test("Kata exports omit deleted issues and unrelated records", () => {
  const records = [
    { kind: "issue", data: { title: "Title", body: "Text" } },
    { kind: "comment", data: { body: "Private" } },
    { kind: "issue", data: { title: "Deleted", deleted_at: "2026-12-01" } },
  ];
  expect(
    sample("issues.jsonl", records.map((r) => JSON.stringify(r)).join("\n")),
  ).toEqual([{ Title: "Title", Text: "Title\n\nText" }]);
});

test("AgentsView text uses byte offsets and excludes tools and deleted messages", () => {
  const rows = [
    { type: "header" },
    { type: "message", role: "user", message_id: 1, text_bytes: 3 },
    { type: "text", message_id: 1, text: "é", offset: 0 },
    { type: "text", message_id: 1, text: "?", offset: 2 },
    { type: "message", role: "tool", message_id: 2, text_bytes: 4 },
    { type: "text", message_id: 2, text: "tool", offset: 0 },
    { type: "message", role: "assistant", message_id: 3, text_bytes: 2 },
    { type: "text", message_id: 3, text: "ok", offset: 0 },
    { type: "message", role: "assistant", message_id: 4, deleted: true },
    { type: "trailer", messages: 4 },
  ];
  const parse = () =>
    sample("conversation.jsonl", rows.map((r) => JSON.stringify(r)).join("\n"));
  expect(parse().map((d) => d.Text)).toEqual(["é?", "ok"]);
  rows[3].offset = 1;
  expect(parse).toThrow("Invalid message text");
  rows.pop();
  expect(parse).toThrow("Incomplete AgentsView");
});

test("DocBank text files remain individual documents", () => {
  expect(sample("doc.md", "# One\n\nTwo")).toEqual([
    { Title: "doc.md", Text: "# One\n\nTwo" },
  ]);
  expect(sample("doc.txt", "Three")).toEqual([
    { Title: "doc.txt", Text: "Three" },
  ]);
});
