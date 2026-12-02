(() => {
  const formatDigits = (raw) => {
    const digits = String(raw || '').replace(/\D/g, '');
    if (!digits) return '';
    const trimmed = digits.replace(/^0+(?=\d)/, '');
    return trimmed.replace(/\B(?=(\d{3})+(?!\d))/g, '.');
  };

  const applyRupiahFormat = (input) => {
    if (!(input instanceof HTMLInputElement)) return;
    const raw = input.value;
    const caret = input.selectionStart;
    const digitsBeforeCaret = caret === null ? null : raw.slice(0, caret).replace(/\D/g, '').length;
    const formatted = formatDigits(raw);
    if (formatted === raw) return;
    input.value = formatted;
    if (digitsBeforeCaret !== null && document.activeElement === input) {
      let seen = 0;
      let nextPos = formatted.length;
      for (let i = 0; i < formatted.length; i += 1) {
        if (seen >= digitsBeforeCaret) {
          nextPos = i;
          break;
        }
        if (/\d/.test(formatted[i])) {
          seen += 1;
        }
      }
      input.setSelectionRange(nextPos, nextPos);
    }
  };

  document.querySelectorAll('[data-rupiah-input]').forEach(applyRupiahFormat);

  document.addEventListener('input', (event) => {
    if (!(event.target instanceof HTMLInputElement)) return;
    if (!event.target.hasAttribute('data-rupiah-input')) return;
    applyRupiahFormat(event.target);
  });

  document.addEventListener('submit', (event) => {
    const form = event.target;
    if (!(form instanceof HTMLFormElement) || form.hasAttribute('data-pos-checkout-form')) {
      return;
    }
    form.querySelectorAll('[data-rupiah-input]').forEach((input) => {
      if (!(input instanceof HTMLInputElement)) return;
      input.value = input.value.replace(/\./g, '').trim();
    });
  });

  document.addEventListener('click', (event) => {
    if (!(event.target instanceof Element)) return;

    const printTrigger = event.target.closest('[data-print-page]');
    if (printTrigger) {
      window.print();
      return;
    }

    const toggle = event.target.closest('[data-password-toggle]');
    if (!(toggle instanceof HTMLButtonElement)) return;
    const targetId = toggle.getAttribute('data-password-toggle');
    if (!targetId) return;
    const input = document.getElementById(targetId);
    if (!(input instanceof HTMLInputElement)) return;

    const show = input.type === 'password';
    input.type = show ? 'text' : 'password';
    const label = show ? 'Sembunyikan sandi' : 'Tampilkan sandi';
    toggle.setAttribute('aria-label', label);
    toggle.setAttribute('aria-pressed', String(show));
    toggle.title = label;

    const showIcon = toggle.querySelector('[data-show-icon]');
    const hideIcon = toggle.querySelector('[data-hide-icon]');
    if (showIcon instanceof Element) showIcon.hidden = show;
    if (hideIcon instanceof Element) hideIcon.hidden = !show;
  });
})();
