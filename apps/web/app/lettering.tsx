"use client";

import { useState, useEffect, useRef } from "react";

export default function Lettering({
  id,
  initial,
  people,
  cn,
}: {
  id: string;
  initial: string;
  people: number;
  cn: boolean;
}) {
  const [text, setText] = useState(initial);
  const [proof, show] = useState("");
  const [error, report] = useState("");
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => {
    show("");
    report("");
    input.current?.setCustomValidity("");
    if (!text.trim()) return;
    const controller = new AbortController();
    let object = "";
    const timer = setTimeout(async () => {
      try {
        const response = await fetch("/api/v1/orders/" + id + "/lettering", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ engraving: text }),
          signal: controller.signal,
        });
        if (!response.ok) {
          if (response.status === 422 && !controller.signal.aborted) {
            const message = cn
              ? "部分字符无法刻印，请改用常用汉字、英文字母或数字。"
              : "Some characters are unavailable. Try letters, numbers or common Chinese characters.";
            input.current?.setCustomValidity(message);
            report(message);
            return;
          }
          throw Error();
        }
        const data = await response.blob();
        if (controller.signal.aborted) return;
        object = URL.createObjectURL(data);
        show(object);
      } catch {
        if (!controller.signal.aborted)
          report(
            cn ? "刻字预览暂时不可用。" : "Lettering preview unavailable.",
          );
      }
    }, 480);
    return () => {
      clearTimeout(timer);
      controller.abort();
      if (object) URL.revokeObjectURL(object);
    };
  }, [text, id, cn]);
  return (
    <div className="lettering">
      <label htmlFor="base-lettering">
        {cn ? "底座艺术刻字" : "Personalized lettering"}
        <small>
          {cn ? "选填" : "Optional"} · {Array.from(text).length}/18
        </small>
      </label>
      <input
        ref={input}
        id="base-lettering"
        name="engraving"
        maxLength={18}
        value={text}
        onChange={(e) => setText(e.target.value)}
        placeholder={cn ? "例如 时光有你、Luna & Leo" : "e.g. Luna & Leo"}
      />
      {text.trim() && (
        <div className="lettering-proof" aria-live="polite">
          {proof ? (
            <img
              alt={(cn ? "浮雕刻字预览 " : "Raised lettering preview ") + text}
              src={proof}
            />
          ) : (
            <small>
              {error || (cn ? "正在排版…" : "Setting the lettering…")}
            </small>
          )}
        </div>
      )}
      {proof &&
        Array.from(text.trim()).length >
          (people === 1 ? 10 : people === 2 ? 15 : 18) && (
          <small className="lettering-hint">
            {cn
              ? "长句的笔画较细，缩短文字会让实物更清晰。"
              : "Shorter inscriptions keep fine strokes clearer in print."}
          </small>
        )}
    </div>
  );
}
