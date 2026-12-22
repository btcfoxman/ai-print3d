import { Check, CircleAlert } from "lucide-react";

type Progress = {
  completed: number;
  title: string;
  english: string;
  hold: boolean;
};

export default function OrderProgress({
  progress,
  cn,
}: {
  progress: Progress;
  cn: boolean;
}) {
  const steps = cn
    ? ["付款", "传图", "选图", "建模", "打印", "质检", "发货", "收货", "完成"]
    : [
        "Pay",
        "Photo",
        "Pick",
        "Model",
        "Print",
        "Check",
        "Ship",
        "Receive",
        "Done",
      ];
  const { completed, hold } = progress;
  return (
    <section
      className={
        "order-progress" + (hold ? " hold" : "") + (cn ? "" : " english")
      }
      aria-label={cn ? "订单进度" : "Order progress"}
    >
      <div className="progress-title" role="status">
        <strong>
          {hold && <CircleAlert size={17} aria-hidden="true" />}
          {cn ? progress.title : progress.english}
        </strong>
        {completed >= 0 && (
          <small>
            {cn ? "已完成" : "Done"} {completed} / {steps.length}
          </small>
        )}
      </div>
      {completed >= 0 && (
        <ol>
          {steps.map((step, i) => {
            const done = i < completed,
              current = i === completed;
            return (
              <li
                key={step}
                className={done ? "done" : current ? "current" : ""}
                aria-current={current ? "step" : undefined}
              >
                <span aria-hidden="true">
                  {done ? (
                    <Check size={15} strokeWidth={3} />
                  ) : current ? (
                    hold ? (
                      "!"
                    ) : (
                      i + 1
                    )
                  ) : null}
                </span>
                <b>{step}</b>
                <em>
                  {done
                    ? cn
                      ? "已完成"
                      : "Completed"
                    : current
                      ? cn
                        ? "当前步骤"
                        : "Current"
                      : cn
                        ? "待完成"
                        : "Upcoming"}
                </em>
              </li>
            );
          })}
        </ol>
      )}
    </section>
  );
}
