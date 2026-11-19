import assert from "node:assert/strict";
import { SHELL } from "./shell-size.js";

assert.deepEqual(SHELL.login, { width: 366, height: 510 });
assert.deepEqual(SHELL.main, { width: 816, height: 557 });
