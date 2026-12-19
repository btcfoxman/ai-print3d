export default function USAddress({
  value,
}: {
  value?: Record<string, string>;
}) {
  return (
    <>
      <label>
        Recipient
        <input
          required
          name="name"
          defaultValue={value?.Name || ""}
          autoComplete="shipping name"
          maxLength={80}
        />
      </label>
      <label>
        Street and apartment
        <input
          required
          name="street"
          defaultValue={value?.Street || ""}
          autoComplete="shipping street-address"
          maxLength={120}
        />
      </label>
      <label>
        City
        <input
          required
          name="city"
          defaultValue={value?.City || ""}
          autoComplete="shipping address-level2"
          maxLength={80}
        />
      </label>
      <div className="row">
        <label>
          State
          <select
            name="state"
            defaultValue={value?.State || ""}
            required

            autoComplete="shipping address-level1"
          >
            <option value="" disabled>
              Select
            </option>
            {"AL AZ AR CA CO CT DE FL GA ID IL IN IA KS KY LA ME MD MA MI MN MS MO MT NE NV NH NJ NM NY NC ND OH OK OR PA RI SC SD TN TX UT VT VA WA WV WI WY"
              .split(" ")
              .map((s) => (
                <option key={s}>{s}</option>
              ))}
          </select>
        </label>
        <label>
          ZIP code
          <input
            required
            name="zip"
            defaultValue={value?.Zip || ""}
            autoComplete="shipping postal-code"
            pattern="[0-9]{5}(-[0-9]{4})?"
            maxLength={10}
          />
        </label>
      </div>
    </>
  );
}
