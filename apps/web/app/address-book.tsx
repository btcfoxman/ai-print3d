"use client";
import { useState, useEffect } from "react";
import { request } from "./api";
import MainlandAddress from "./mainland-address";
import USAddress from "./us-address";

type Entry = { id: string; delivery: Record<string, string> };
export type Shipping = { delivery: Record<string, string>; addressId?: string };
type Props = {
  cn: boolean;
  busy?: boolean;
  action?: string;
  onUse?: (s: Shipping) => void;
};

export default function AddressBook({ cn, busy, action, onUse }: Props) {
  const t = (en: string, zh: string) => (cn ? zh : en);
  const url = "/account/addresses?region=" + (cn ? "cn" : "us");
  const [book, setBook] = useState<Entry[]>(),
    [id, pick] = useState(""),
    [editing, edit] = useState<"add" | "edit" | "">(""),
    [saving, setSaving] = useState(false),
    [error, setError] = useState(""),
    [reload, retry] = useState(0);
  const entry = book?.find((e) => e.id === id);
  const loading = t("Loading addresses…", "正在读取地址…");
  useEffect(() => {
    let active = true;
    setBook(undefined);
    setError("");
    edit("");
    request(url)
      .then((rows: Entry[]) => {
        if (!active) return;
        setBook(rows);
        pick(rows[0]?.id || "");
      })
      .catch(() => {
        if (active)
          setError(
            t(
              "Cannot load addresses. Check your sign-in.",
              "地址读取失败，请检查登录状态。",
            ),
          );
      });
    return () => {
      active = false;
    };
  }, [url, reload]);
  if (!book)
    return (
      <div className="address-book">
        {error ? (
          <>
            <span role="alert">{error}</span>
            <button className="outline" onClick={() => retry((n) => n + 1)}>
              {t("Retry", "重新读取")}
            </button>
          </>
        ) : (
          loading
        )}
      </div>
    );
  const adding = editing === "add" || !book.length;
  const fields = adding || editing === "edit";
  const value = adding ? undefined : entry?.delivery;
  const disabled = !!busy || saving;
  const checkout = onUse && (!editing || !book.length);
  async function change(
    op: string,
    delivery?: Record<string, string>,
    makeDefault = false,
  ) {
    if (disabled) return;
    if (
      op === "delete" &&
      !window.confirm(
        t(
          "Remove this address? Existing orders will keep their shipping details.",
          "删除这个收货地址？已下单的收件信息保持不变。",
        ),
      )
    )
      return;
    setSaving(true);
    setError("");
    try {
      const next: Entry[] = await request(url, {
        action: op,
        id: adding ? "" : id,
        delivery,
        makeDefault,
      });
      const match =
        delivery &&
        next.find((e) =>
          Object.entries(delivery).every(
            ([k, v]) => e.delivery[k[0].toUpperCase() + k.slice(1)] === v,
          ),
        );
      setBook(next);
      pick(match?.id || next[0]?.id || "");
      edit("");
    } catch {
      setError(
        t(
          "Could not save changes. Check the address or reload.",
          "未能保存，请核对收货信息或重新读取。",
        ),
      );
    } finally {
      setSaving(false);
    }
  }
  return (
    <form
      className="delivery address-book"
      onSubmit={(e) => {
        e.preventDefault();
        if (disabled) return;
        const form = new FormData(e.currentTarget);
        const makeDefault = form.has("makeDefault");
        form.delete("makeDefault");
        form.delete("choice");
        const delivery = fields
          ? (Object.fromEntries(form) as Record<string, string>)
          : entry?.delivery;
        if (!delivery) return;
        if (checkout && onUse)
          onUse({ delivery, addressId: fields ? undefined : id });
        else if (fields) void change("save", delivery, makeDefault);
      }}
    >
      <strong>
        {fields
          ? adding
            ? t("New shipping address", "新增收货地址")
            : t("Edit address", "修改收货地址")
          : t("Ship to", "收货地址")}
      </strong>
      {fields ? (
        <fieldset key={editing + id} disabled={disabled}>
          {cn ? <MainlandAddress value={value} /> : <USAddress value={value} />}
          {book.length > 0 && (adding || id !== book[0].id) && (
            <label className="address-default">
              <input type="checkbox" name="makeDefault" />
              {t("Make default", "设为默认收货地址")}
            </label>
          )}
          {!book.length && (
            <small>
              {t(
                "This will be saved as your default address.",
                "将保存为默认地址，下次购买可直接使用。",
              )}
            </small>
          )}
          {book.length > 0 && (
            <button
              className="text"
              type="button"
              onClick={() => {
                edit("");
                setError("");
              }}
            >
              {t("Cancel", "取消修改")}
            </button>
          )}
        </fieldset>
      ) : (
        <>
          {book.map(({ id: key, delivery: d }, i) => (
            <label className="address-line" key={key}>
              <input
                type="radio"
                name="choice"
                checked={id === key}
                disabled={disabled}
                onChange={() => pick(key)}
              />
              <span>
                {d.Name}　{d.Phone}
                {i === 0 && <b>{t("Default", "默认")}</b>}
                <small>
                  {cn
                    ? d.State + " " + d.City + " " + d.Street
                    : d.Street + ", " + d.City + ", " + d.State + " " + d.Zip}
                </small>
              </span>
            </label>
          ))}
          <div className="address-actions">
            <button
              type="button"
              disabled={disabled}
              onClick={() => edit("edit")}
            >
              {t("Edit", "修改")}
            </button>
            {book[0].id !== id && (
              <button
                type="button"
                disabled={disabled}
                onClick={() => change("default")}
              >
                {t("Set default", "设为默认")}
              </button>
            )}
            <button
              type="button"
              disabled={disabled}
              onClick={() => change("delete")}
            >
              {t("Delete", "删除")}
            </button>
            <button
              type="button"
              disabled={disabled}
              onClick={() => edit("add")}
            >
              {t("+ Add address", "＋ 新增地址")}
            </button>
          </div>
        </>
      )}
      {error && (
        <div role="alert">
          {error}{" "}
          <button type="button" onClick={() => retry((n) => n + 1)}>
            {t("Reload", "重新读取")}
          </button>
        </div>
      )}
      {(fields || checkout) && (
        <button className="primary" disabled={disabled}>
          {disabled ? "…" : checkout ? action : t("Save address", "保存地址")}
        </button>
      )}
    </form>
  );
}
