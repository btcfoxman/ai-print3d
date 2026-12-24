import { ScanLine } from "lucide-react";
import type { PrintReport } from "./material-flow";

export function InspectionReport({
  report: r,
  mode,
}: {
  report: PrintReport;
  mode?: string;
}) {
  const values = [
    ["水密性", r.watertight ? "是" : "否"],
    ["非流形边", r.nonmanifold],
    ["开放边", r.opened],
    ["实体连通块", r.bodies],
    ["自交穿透边", r.crossings ?? "未检测"],
    ["底面接触", r.flat ? r.contact + " mm²" : "需检查"],
    ["最小采样壁厚", r.minimum == null ? "未检测" : r.minimum + " mm"],
    ["悬垂面占比", r.overhang + "%"],
  ];
  return (
    <div className={"print-report" + (r.blocked ? " rejected" : "")}>
      <div className="inspection-heading">
        <ScanLine size={16} />
        <b>
          {mode === "slice"
            ? "切片前复检"
            : mode === "check"
              ? "模型检测"
              : "精修后检测"}
        </b>
        <span>
          {r.blocked
            ? "检查未通过"
            : r.thin
              ? "结构通过 · 复核薄壁"
              : "结构通过"}
        </span>
        <small>{r.dimensions.join(" × ")} mm</small>
      </div>
      <div className="wall-reading">
        壁厚 &lt; {r.limit} mm{" "}
        <strong>{r.percent == null ? "未检测" : r.percent + "%"}</strong>
        {r.changed > 0 && (
          <span>
            加厚前 {r.before}% · 已调整 {r.changed.toLocaleString()} 个顶点
          </span>
        )}
        {r.valid > 0 && (
          <small>
            表面积估算 · {r.thin.toLocaleString()} / {r.valid.toLocaleString()}{" "}
            个有效采样点
          </small>
        )}
      </div>
      <dl>
        {values.map(([k, v]) => (
          <div key={k}>
            <dt>{k}</dt>
            <dd>{v}</dd>
          </div>
        ))}
      </dl>
      {r.blocked && (
        <p>
          {!r.solid ? "网格未形成有效实体。" : ""}
          {r.bodies !== 1 ? "请检查分离零件与底座连接。" : ""}
          {!r.flat ? "底部悬空或平面接触不足。" : ""}
          {!!r.crossings ? "请检查穿透区域。" : ""}
          {r.samples > 0 && r.valid < r.samples * 0.98 ? "有效测量不足。" : ""}
          {Math.max(...r.dimensions.slice(0, 2)) > 230
            ? "尺寸超过打印范围。"
            : ""}
        </p>
      )}
      <small>
        {r.thin > 0 ? "打开对应模型查看薄壁标记。" : ""}
        请核对细小零件和支撑。悬垂按偏离竖直超过 45° 的朝下面计算，排除贴床面。
      </small>
      <details>
        <summary>检测口径</summary>
        <p>
          按表面积分布采样，沿内法线测量至首次出射面的距离。有效{" "}
          {r.valid.toLocaleString()} / {r.samples.toLocaleString()}{" "}
          点，最小值仅代表采样结果。底面接触按床面 0.05 mm
          范围内近水平面估算。自交统计穿过非相邻三角面的边，未包含相切及共面重叠。
        </p>
      </details>
    </div>
  );
}
