export default function MainlandAddress({
  value,
}: {
  value?: Record<string, string>;
}) {
  return (
    <>
      {" "}
      <div className="row">
        <label>
          收件人
          <input
            name="name"
            defaultValue={value?.Name || ""}
            autoComplete="shipping name"
            required
            maxLength={40}
          />
        </label>
        <label>
          手机号码
          <input
            name="phone"
            defaultValue={value?.Phone || ""}
            type="tel"
            inputMode="numeric"
            autoComplete="shipping tel"
            placeholder="11 位手机号"
            pattern="1[3-9][0-9]{9}"
            required
            maxLength={11}
          />
        </label>
      </div>
      <div className="row">
        <label>
          省份
          <select
            name="state"
            defaultValue={value?.State || ""}
            autoComplete="shipping address-level1"

            required
          >
            <option value="" disabled>
              请选择
            </option>
            {"北京 天津 河北 山西 内蒙古 辽宁 吉林 黑龙江 上海 江苏 浙江 安徽 福建 江西 山东 河南 湖北 湖南 广东 广西 海南 重庆 四川 贵州 云南 西藏 陕西 甘肃 青海 宁夏 新疆"
              .split(" ")
              .map((s) => (
                <option key={s}>{s}</option>
              ))}
          </select>
        </label>
        <label>
          市、区县
          <input
            name="city"
            defaultValue={value?.City || ""}
            autoComplete="shipping address-level2"
            placeholder="如 杭州市西湖区"
            required
            maxLength={40}
          />
        </label>
      </div>
      <label>
        详细地址
        <input
          name="street"
          defaultValue={value?.Street || ""}
          autoComplete="shipping street-address"
          placeholder="街道、小区和门牌号"
          minLength={4}
          required
          maxLength={60}
        />
      </label>
    </>
  );
}
