import { isArmored, loginRedirect, passwordProblem, requireChallenge, signingControls } from "./recovery-controls.mjs";

const $ = (id) => document.getElementById(id);
let pending = null, busy = false;

const form = $("recover-form");
const requestButton = $("recover-request");
const submitButton = $("recover-submit");
const requestStatus = $("recover-request-status");
const errorBox = $("recover-error");
const signature = $("recover-signature");
const password = $("recover-password");
const confirmation = $("recover-confirmation");
const renderSigning = signingControls({
  challenge: $("recover-challenge"), command: $("recover-command"),
  copyChallenge: $("recover-copy-challenge"), copyCommand: $("recover-copy-command"),
  copyStatus: $("recover-copy-status"), expiry: $("recover-expiry"),
});

$("recover-http-warning").hidden = location.protocol !== "http:";
$("recover-steps").hidden = false;

function showError(message = "") {
  errorBox.textContent = message;
  errorBox.hidden = !message;
}
function setBusy(value) {
  busy = requestButton.disabled = submitButton.disabled = value;
}
function showChallenge(data) {
  pending = data;
  form.reset();
  renderSigning(data);
  $("recover-origin").textContent = data?.origin ?? "";
  $("recover-fingerprint").textContent = data?.fingerprint ?? "";
  form.hidden = !data;
  requestButton.textContent = data ? "重新生成挑战" : "生成挑战";
}
async function request(path, body) {
  const response = await fetch(path, {
    method: "POST", cache: "no-store", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body),
  });
  const data = await response.json().catch(() => null);
  if (!response.ok || !data) throw new Error(data?.error || `请求失败（${response.status}）`);
  return data;
}

requestButton.onclick = async () => {
  if (busy) return;
  showError();
  setBusy(true);
  requestStatus.textContent = "正在生成挑战…";
  try {
    showChallenge(requireChallenge(await request("/admin/recover/challenge", {})));
    requestStatus.textContent = "挑战已生成。请在当前浏览器完成签名验证。";
  } catch (e) { requestStatus.textContent = ""; showError(e.message); }
  finally { setBusy(false); }
};

form.onsubmit = async (event) => {
  event.preventDefault();
  if (!pending || busy) return;
  showError();
  const signedMessage = signature.value;
  const newPassword = password.value;
  if (!isArmored(signedMessage, "SIGNED MESSAGE")) { showError("请粘贴 GnuPG 输出的完整明文签名文本"); signature.focus(); return; }
  const problem = passwordProblem(newPassword, confirmation.value);
  if (problem) { showError(problem); (newPassword === confirmation.value ? password : confirmation).focus(); return; }
  setBusy(true);
  try {
    const result = await request("/admin/recover/complete", { challengeId: pending.challengeId, signedMessage, newPassword, confirmation: confirmation.value });
    if (!result.ok) throw new Error("服务器未确认密码已重置");
    showChallenge(null);
    requestStatus.textContent = "密码已重置，正在返回登录页。";
    location.assign(loginRedirect(result.redirect));
  } catch (e) { showError(e.message); }
  finally { setBusy(false); }
};
