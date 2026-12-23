// Approve all: ticks every protected-file approval in the same form. It only sets ticks.
document.addEventListener('click', function (ev) {
  var btn = ev.target.closest && ev.target.closest('[data-approve-all]');
  if (!btn || !btn.form) return;
  btn.form.querySelectorAll('input[type=checkbox][name=ask_file], input[type=checkbox][name=ask_ok]').forEach(function (box) {
    box.checked = true;
  });
});
