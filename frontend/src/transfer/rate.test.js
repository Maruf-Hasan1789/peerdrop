import test from "node:test";
import assert from "node:assert/strict";
import {describeProgress, formatTimeLeft, RateMeter} from "./rate.js";

const MB = 1024 * 1024;

test("the speed ignores what was already there", () => {
    const m = new RateMeter();
    m.add(200 * MB, 0); // resumed
    assert.equal(m.rate(500), null);
    assert.equal(m.rate(2000), null); // a short gap is not a stall
    assert.equal(m.rate(3000), 0);
    m.add(210 * MB, 1000);
    assert.equal(m.rate(1000), 10 * MB);
});

test("the speed follows changes and drops to zero when nothing arrives", () => {
    const m = new RateMeter();
    for (let s = 0; s <= 20; s++) m.add(s * 10 * MB, s * 1000);
    assert.equal(m.rate(20000), 10 * MB);
    for (let s = 1; s <= 10; s++) m.add((200 + s * 2) * MB, 20000 + s * 1000);
    assert.equal(m.rate(30000), 2 * MB);
    assert.ok(m.rate(33000) < 2 * MB);
    assert.equal(m.rate(60000), 0);
});

test("time left", () => {
    const cases = {2: "a few seconds left", 11: "15 s left", 57: "1 min left", 55: "55 s left", 59: "1 min left", 200: "3 min left",
        3600: "1 h left", 4800: "1 h 20 min left", 1e6: "more than a day left"};
    for (const [s, text] of Object.entries(cases)) assert.equal(formatTimeLeft(Number(s)), text);
});

test("progress line", () => {
    assert.equal(describeProgress(0, 100 * MB, null), "0 B of 100 MB");
    assert.equal(describeProgress(50 * MB, 100 * MB, 10 * MB), "50.0 MB of 100 MB · 10.0 MB/s · 5 s left");
    assert.equal(describeProgress(50 * MB, 100 * MB, 0), "50.0 MB of 100 MB · waiting…");
    assert.equal(describeProgress(100 * MB, 100 * MB, 10 * MB), "100 MB of 100 MB");
});
