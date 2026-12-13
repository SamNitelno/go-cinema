document.querySelectorAll("[data-seat-picker]").forEach((picker) => {
  const output = picker.querySelector("[data-selection]");
  if (!output) return;

  const updateSelection = () => {
    const seat = picker.querySelector('input[name="seat"]:checked');
    if (seat) {
      output.textContent = "Ряд " + seat.dataset.row + ", место " + seat.dataset.seat + ".";
    }
  };

  picker.addEventListener("change", updateSelection);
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
