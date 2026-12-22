import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const P = require("../static/js/prefs.js");

const convs = [
  { id: 1, dm: false, name: "general", last: 10 },
  { id: 2, dm: false, name: "ops", last: 30 },
  { id: 3, dm: false, name: "alpha", last: 20 },
  { id: 4, dm: true, name: "bob", last: 5 },
];

test("defaults: everything in Channels and Direct messages", () => {
  const lay = P.layout(P.defaults(), convs);
  assert.equal(lay.sections.length, 1);
  assert.equal(lay.sections[0].id, P.FAV);
  assert.deepEqual(lay.channels.map((c) => c.id), [3, 1, 2]);
  assert.deepEqual(lay.dms.map((c) => c.id), [4]);
});

test("favourites and custom sections take conversations out of the defaults", () => {
  let st = P.defaults();
  st = P.apply(st, { op: "place", ch: 2, to: P.FAV });
  st = P.apply(st, { op: "addSection", id: "abc", name: "  Clients \n team " });
  st = P.apply(st, { op: "place", ch: 4, to: "abc" });
  st = P.apply(st, { op: "place", ch: 1, to: "abc", index: 0 });
  const lay = P.layout(st, convs);
  assert.deepEqual(lay.sections.map((s) => [s.id, s.name, s.items.map((c) => c.id)]), [
    [P.FAV, "Favourites", [2]],
    ["abc", "Clients team", [1, 4]],
  ]);
  assert.deepEqual(lay.channels.map((c) => c.id), [3]);
  assert.deepEqual(lay.dms, []);
  // A conversation lives in one section only.
  st = P.apply(st, { op: "place", ch: 2, to: "abc" });
  assert.equal(P.sectionOf(st, 2), "abc");
  assert.deepEqual(P.layout(st, convs).sections[0].items, []);
  st = P.apply(st, { op: "place", ch: 2, to: "" });
  assert.equal(P.sectionOf(st, 2), "");
});

test("sorting inside a section", () => {
  let st = P.apply(P.defaults(), { op: "place", ch: 1, to: P.FAV });
  st = P.apply(st, { op: "place", ch: 2, to: P.FAV });
  st = P.apply(st, { op: "place", ch: 3, to: P.FAV });
  const ids = (s) => P.layout(s, convs).sections[0].items.map((c) => c.id);
  assert.deepEqual(ids(st), [1, 2, 3]);
  assert.deepEqual(ids(P.apply(st, { op: "sort", id: P.FAV, sort: "alpha" })), [3, 1, 2]);
  assert.deepEqual(ids(P.apply(st, { op: "sort", id: P.FAV, sort: "recent" })), [2, 3, 1]);
  assert.deepEqual(ids(P.apply(st, { op: "sort", id: P.FAV, sort: "bogus" })), [1, 2, 3]);
});

test("Favourites can't be renamed, deleted or moved", () => {
  let st = P.apply(P.defaults(), { op: "renameSection", id: P.FAV, name: "Stars" });
  st = P.apply(st, { op: "deleteSection", id: P.FAV });
  st = P.apply(st, { op: "addSection", id: P.FAV, name: "dup" });
  assert.equal(st.sections.length, 1);
  assert.equal(st.sections[0].name, "Favourites");
});

test("moveSection is absolute, so replaying it is harmless", () => {
  let st = P.defaults();
  for (const id of ["a", "b", "c"]) st = P.apply(st, { op: "addSection", id, name: id });
  const order = (s) => s.sections.map((x) => x.id).join(",");
  const op = { op: "moveSection", id: "c", index: 1 };
  st = P.apply(st, op);
  assert.equal(order(st), "fav,c,a,b");
  assert.equal(order(P.apply(st, op)), "fav,c,a,b");
  assert.equal(order(P.apply(st, { op: "moveSection", id: "c", index: 0 })), "fav,c,a,b");
  assert.equal(order(P.apply(st, { op: "moveSection", id: "c", index: 99 })), "fav,a,b,c");
  assert.equal(order(P.apply(st, { op: "moveSection", id: P.FAV, index: 2 })), "fav,c,a,b");
});

test("replaying operations on another device's version keeps both changes", () => {
  // Device A and B both start from the same state.
  const base = P.apply(P.defaults(), { op: "addSection", id: "w", name: "Work" });
  const remote = P.apply(base, { op: "place", ch: 1, to: P.FAV }); // B saved first
  const mine = [{ op: "place", ch: 2, to: "w" }, { op: "collapse", key: "dms", on: true }];
  const merged = P.applyAll(remote, mine);
  assert.equal(P.sectionOf(merged, 1), P.FAV);
  assert.equal(P.sectionOf(merged, 2), "w");
  assert.equal(merged.c.dms, true);
  // A section deleted elsewhere: placing into it is a no-op, not an error.
  const gone = P.apply(remote, { op: "deleteSection", id: "w" });
  assert.equal(P.sectionOf(P.applyAll(gone, mine), 2), "");
});

test("normalize repairs anything", () => {
  for (const raw of [null, 5, "x", [], { sections: "no" }, { sections: [null, 3, { id: "BAD ID" }] }]) {
    const st = P.normalize(raw);
    assert.equal(st.sections[0].id, P.FAV);
  }
  const st = P.normalize({
    sections: [
      { id: "a", name: "<b>x</b>", ids: [1, 1, -2, "3", 4.5, 5], sort: "alpha", c: "yes" },
      { id: "a", name: "dup", ids: [6] },
      { id: "b", name: "", ids: [5, 7] },
    ],
    c: { channels: true, dms: 1 },
  });
  assert.deepEqual(st.sections.map((s) => [s.id, s.name, s.ids, s.sort, s.c]), [
    [P.FAV, "Favourites", [], "manual", false],
    ["a", "<b>x</b>", [1, 5], "alpha", false],
    ["b", "Section", [7], "manual", false],
  ]);
  assert.deepEqual(st.c, { channels: true, dms: false });
});

test("limits", () => {
  let st = P.defaults();
  for (let i = 0; i < P.MAX_SECTIONS + 5; i++) st = P.apply(st, { op: "addSection", id: "s" + i, name: "S" + i });
  assert.equal(st.sections.length, P.MAX_SECTIONS + 1);
  st = P.defaults();
  for (let i = 1; i <= P.MAX_IDS + 10; i++) st = P.apply(st, { op: "place", ch: i, to: P.FAV });
  assert.equal(st.sections[0].ids.length, P.MAX_IDS);
  assert.equal(P.apply(st, { op: "addSection", id: "x", name: "   " }).sections.length, 1);
  assert.match(P.newSectionID([1, 2, 255, 40]), /^[a-z0-9]{4}$/);
});

test("layout skips conversations that are gone", () => {
  const st = P.apply(P.defaults(), { op: "place", ch: 99, to: P.FAV });
  assert.deepEqual(P.layout(st, convs).sections[0].items, []);
});

// Shared with the Go SDK (pkg/client/prefs_test.go), so both clients
// apply sidebar operations alike.
test("operations match the Go SDK's cases", () => {
  const cases = JSON.parse(require("node:fs").readFileSync(new URL("../../../pkg/client/testdata/sidebar_ops.json", import.meta.url), "utf8"));
  assert.ok(cases.length >= 4);
  for (const c of cases) assert.deepEqual(P.applyAll(c.start, c.ops), c.want, c.name);
});
