"use client";
import { useState } from "react";
import { LockKeyhole, ShieldCheck, Trash2 } from "lucide-react";

type Text = (english: string, chinese: string) => string;

export function ViewingPassword({
  t,
  submit,
  busy,
  editing = false,
}: {
  t: Text;
  submit: (password: string) => Promise<void>;
  busy: boolean;
  editing?: boolean;
}) {
  const [error, say] = useState("");
  return (
    <form
      className="pin-form"
      onSubmit={async (e) => {
        e.preventDefault();
        const form = e.currentTarget;
        const body = new FormData(form);
        const password = String(body.get("pin"));
        if (editing && password !== body.get("repeat")) {
          say(t("The passwords do not match.", "两次密码不一致，请重新输入。"));
          return;
        }
        say("");
        form.reset();
        await submit(password);
      }}
    >
      <label>
        {t("6-digit viewing password", "6 位数字查看密码")}
        <input
          required
          name="pin"
          type="password"
          inputMode="numeric"
          pattern="[0-9]{6}"
          maxLength={6}
          autoComplete="off"
          placeholder="••••••"
        />
      </label>
      {editing && (
        <label>
          {t("Repeat password", "再次输入密码")}
          <input
            required
            name="repeat"
            type="password"
            inputMode="numeric"
            pattern="[0-9]{6}"
            maxLength={6}
            autoComplete="off"
            placeholder="••••••"
          />
        </label>
      )}
      {error && <p role="alert">{error}</p>}
      <button className="primary" disabled={busy}>
        {busy
          ? "…"
          : editing
            ? t("Save password", "保存密码")
            : t("Open memory", "查看回忆")}
      </button>
    </form>
  );
}

export function SpacePrivacy({
  t,
  locked,
  change,
}: {
  t: Text;
  locked: boolean;
  change: (action: string, body: object) => Promise<void>;
}) {
  const [mode, select] = useState(""),
    [busy, lock] = useState(false),
    [notice, say] = useState("");
  function open(next: string) {
    say("");
    select(next);
  }
  async function update(action: string, body: object) {
    lock(true);
    say("");
    try {
      await change(action, body);
      select("");
      say(
        action === "delete-space"
          ? ""
          : mode === "clear"
            ? t("Password removed.", "查看密码已取消。")
            : t(
                "Password saved. Share it separately with the recipient.",
                "密码已保存，请单独告知收礼人。",
              ),
      );
    } catch {
      say(
        t(
          "Unable to save. Refresh and check your access.",
          "操作未完成，请刷新确认账号权限后重试。",
        ),
      );
    } finally {
      lock(false);
    }
  }
  return (
    <section className="space-privacy">
      <h3>
        <ShieldCheck size={20} />
        {t("Memory privacy", "回忆空间隐私")}
      </h3>
      <p>
        {locked
          ? t(
              "Each scan requires your password.",
              "已加密，每次扫码都需要输入查看密码。",
            )
          : t(
              "After publication, anyone with the QR code can watch.",
              "未加密，发布后持码人可直接观看。",
            )}
      </p>
      {mode === "" ? (
        <>
          <div className="row">
            <button className="outline" onClick={() => open("edit")}>
              <LockKeyhole size={16} />
              {locked
                ? t("Change password", "修改密码")
                : t("Set password", "设置查看密码")}
            </button>
            {locked && (
              <button onClick={() => open("clear")}>
                {t("Remove password", "取消密码")}
              </button>
            )}
          </div>
          <button className="danger" onClick={() => open("delete")}>
            <Trash2 size={16} />
            {t("Delete memory space", "注销回忆空间")}
          </button>
        </>
      ) : (
        <>
          {mode === "edit" && (
            <ViewingPassword
              t={t}
              busy={busy}
              editing
              submit={(password) => update("space-password", { password })}
            />
          )}
          {mode === "clear" && (
            <>
              <p>
                {t(
                  "Anyone with the QR code will be able to watch the published film. Continue?",
                  "取消后所有持码人都可以直接观看已发布短片，确认取消密码吗？",
                )}
              </p>
              <button
                disabled={busy}
                className="outline"
                onClick={() => update("space-password", { disable: true })}
              >
                {t("Confirm removal", "确认取消密码")}
              </button>
            </>
          )}
          {mode === "delete" && (
            <form
              className="delete-box"
              onSubmit={(e) => {
                e.preventDefault();
                update("delete-space", { confirm: "DELETE" });
              }}
            >
              <b>
                {t("Permanently delete this memory?", "确认永久注销此空间？")}
              </b>
              <p>
                {t(
                  "All memory photos, drafts and films will be deleted. The recipient will lose access. The QR code will show a closure notice. This cannot be undone. Your order stays intact.",
                  "空间照片、草稿和短片将永久删除，收礼人的管理权也会失效。扫码仅显示注销提示，无法恢复。摆件订单不受影响。",
                )}
              </p>
              <label>
                {t("Type DELETE to confirm", "输入 DELETE 确认注销")}
                <input
                  required
                  pattern="DELETE"
                  autoComplete="off"
                  placeholder="DELETE"
                />
              </label>
              <button className="primary" disabled={busy}>
                {t("Delete permanently", "永久注销")}
              </button>
            </form>
          )}
          <button onClick={() => open("")} disabled={busy}>
            {t("Cancel", "返回")}
          </button>
        </>
      )}
      {notice && <p role="status">{notice}</p>}
    </section>
  );
}
