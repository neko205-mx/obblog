const encoder = new TextEncoder();

export function passwordProblem(password, confirmation) {
  const length = encoder.encode(password).length;
  if (length < 8 || length > 1024) return "密码需要 8 至 1024 字节";
  if (password !== confirmation) return "两次密码输入不一致";
  return "";
}

export function isArmored(value, label) {
  // Inspect only the envelope here; send the original pasted text to the server.
  const text = value.trim().replace(/\r\n/g, "\n");
  const footer = label === "SIGNED MESSAGE" ? "SIGNATURE" : label;
  return text.startsWith(`-----BEGIN PGP ${label}-----\n`) && text.endsWith(`\n-----END PGP ${footer}-----`);
}

async function copyField(field, status, label) {
  if (!field.value) return;
  try {
    await navigator.clipboard.writeText(field.value);
    status.textContent = `已复制${label}。`;
  } catch {
    field.focus();
    field.select();
    status.textContent = `已选中${label}，请使用系统复制操作。`;
  }
}

export function signingControls({ challenge, command, copyChallenge, copyCommand, copyStatus, expiry }) {
  copyChallenge.onclick = () => copyField(challenge, copyStatus, "挑战文本");
  copyCommand.onclick = () => copyField(command, copyStatus, "签名命令");
  return (data) => {
    challenge.value = data?.challenge ?? "";
    command.value = data?.command ?? "";
    copyStatus.textContent = "";
    const expiresAt = data?.expiresAt;
    const date = typeof expiresAt === "number"
      ? new Date(expiresAt < 1e12 ? expiresAt * 1000 : expiresAt)
      : new Date(expiresAt || NaN);
    expiry.textContent = Number.isFinite(date.getTime()) ? date.toLocaleString("zh-CN") : "—";
  };
}

export function requireChallenge(data) {
  if (!["challengeId", "challenge", "command", "fingerprint", "origin"].every(key => typeof data?.[key] === "string" && data[key])) {
    throw new Error("服务器未返回完整的签名挑战，请重试");
  }
  return data;
}

export function loginRedirect(redirect) {
  return redirect === "/admin/login" ? redirect : "/admin/login";
}
