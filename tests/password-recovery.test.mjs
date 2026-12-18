import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { runInNewContext } from "node:vm";

const read = name => readFileSync(new URL(`../internal/web/static/${name}`, import.meta.url), "utf8");
const markup = read("recover.html");
const challenge = {
  challengeId: "nonce-id", challenge: "OBVAULT-PASSWORD-RECOVERY/v1\nnonce: N",
  command: "printf '%s\\n' 'test challenge' | gpg --clearsign --output -", fingerprint: "FINGERPRINT",
  origin: "https://vault.example.test", expiresAt: "2026-12-17T16:00:00Z",
};
const signedMessage = "-----BEGIN PGP SIGNED MESSAGE-----\r\nHash: SHA256\r\n\r\nnonce: N\r\n-----BEGIN PGP SIGNATURE-----\r\nQ\r\n-----END PGP SIGNATURE-----\r\n";

function setup({ protocol = "https:", clipboard = true } = {}) {
  const calls = [], copies = [], redirects = [], nodes = new Map();
  function get(id) {
    assert.ok(markup.includes(`id="${id}"`));
    if (!nodes.has(id)) nodes.set(id, {
      value: "", hidden: id === "recover-form",
      focus() { this.focused = true; }, select() { this.selected = true; },
      reset() { for (const field of ["recover-signature", "recover-password", "recover-confirmation"]) get(field).value = ""; },
    });
    return nodes.get(id);
  }
  const controls = read("recovery-controls.mjs").replace(/^export /gm, "");
  const page = read("recover.js").replace(/^import .*\n/, "");
  runInNewContext(`${controls}\n${page}`, {
    TextEncoder,
    document: { getElementById: get },
    location: { protocol, assign: path => redirects.push(path) },
    navigator: clipboard ? { clipboard: { async writeText(value) { copies.push(value); } } } : {},
    async fetch(path, options) {
      calls.push({ path, ...options, body: JSON.parse(options.body) });
      assert.equal(options.method, "POST");
      assert.equal(options.cache, "no-store");
      if (path.endsWith("/challenge")) return Response.json(challenge);
      return Response.json({ ok: true, redirect: "/admin/login" });
    },
  });
  return {
    get, calls, copies, redirects,
    begin: () => get("recover-request").onclick(),
    submit: () => get("recover-form").onsubmit({ preventDefault() {} }),
  };
}

test("password recovery copies the command and challenge, then submits the pasted signature without a file", async () => {
  const ui = setup();
  assert.match(read("login.html"), /href="\/admin\/recover"/);
  assert.doesNotMatch(markup, /type="file"|\bdownload(?:=|\s|>)/i);
  await ui.submit();
  assert.equal(ui.calls.length, 0);
  await ui.begin();
  assert.equal(ui.get("recover-form").hidden, false);
  assert.equal(ui.get("recover-origin").textContent, challenge.origin);
  assert.equal(ui.get("recover-fingerprint").textContent, challenge.fingerprint);
  await ui.get("recover-copy-command").onclick();
  await ui.get("recover-copy-challenge").onclick();
  assert.deepEqual(ui.copies, [challenge.command, challenge.challenge]);
  ui.get("recover-signature").value = signedMessage;
  ui.get("recover-password").value = "new-test-password";
  ui.get("recover-confirmation").value = "different";
  await ui.submit();
  assert.equal(ui.calls.length, 1);
  ui.get("recover-confirmation").value = "new-test-password";
  await ui.submit();
  assert.deepEqual(ui.calls.map(({path, body}) => [path, body]), [
    ["/admin/recover/challenge", {}],
    ["/admin/recover/complete", {
      challengeId: challenge.challengeId, signedMessage, newPassword: "new-test-password", confirmation: "new-test-password",
    }],
  ]);
  assert.deepEqual(ui.redirects, ["/admin/login"]);
  assert.equal(ui.get("recover-password").value, "");
});

test("HTTP allows recovery, warns about plaintext and offers manual copy without a clipboard API", async () => {
  const ui = setup({ protocol: "http:", clipboard: false });
  assert.equal(ui.get("recover-http-warning").hidden, false);
  assert.equal(ui.get("recover-steps").hidden, false);
  await ui.begin();
  assert.equal(ui.calls[0].path, "/admin/recover/challenge");
  await ui.get("recover-copy-command").onclick();
  assert.equal(ui.get("recover-command").selected, true);
  ui.get("recover-signature").value = signedMessage;
  ui.get("recover-password").value = ui.get("recover-confirmation").value = "new-test-password";
  await ui.submit();
  assert.equal(ui.calls[1].path, "/admin/recover/complete");
  assert.deepEqual(ui.redirects, ["/admin/login"]);
});
