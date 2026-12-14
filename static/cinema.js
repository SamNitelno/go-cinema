document.querySelectorAll("[data-seat-picker]").forEach((picker) => {
  const output = picker.querySelector("[data-selection]");
  if (!output) return;

  const prompt = output.textContent;
  const sell = picker.querySelector("[data-sell]");
  const price = Number(picker.dataset.price);
  const format = new Intl.NumberFormat("ru-RU");

  const updateSelection = () => {
    const selected = picker.querySelectorAll('input[name="seat"]:checked');
    const rows = new Map();
    for (const seat of selected) {
      const { row, seat: number } = seat.dataset;
      if (!rows.has(row)) rows.set(row, []);
      rows.get(row).push(number);
    }

    const positions = Array.from(rows, ([row, seats]) => {
      const label = seats.length === 1 ? "место" : "места";
      return "Ряд " + row + ", " + label + " " + seats.join(", ") + ".";
    });
    output.textContent = positions.join(" ") || prompt;
    if (sell) {
      sell.disabled = selected.length === 0;
      const caption = selected.length === 1 ? "Продать билет" : "Продать билеты";
      sell.textContent = selected.length ? caption + " · " + format.format(selected.length * price) + " ₽" : caption;
    }
  };

  picker.addEventListener("change", updateSelection);
  window.addEventListener("pageshow", updateSelection);
  updateSelection();
});

document.querySelectorAll("[data-print]").forEach((button) => {
  button.addEventListener("click", () => window.print());
});

document.querySelectorAll("form[data-confirm]").forEach((form) => {
  form.addEventListener("submit", (event) => {
    if (!window.confirm(form.dataset.confirm)) event.preventDefault();
  });
});
