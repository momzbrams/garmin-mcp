const copyButton = document.querySelector('[data-copy]');
const toast = document.querySelector('.toast');

copyButton?.addEventListener('click', async () => {
  try {
    await navigator.clipboard.writeText(copyButton.dataset.copy);
    copyButton.textContent = 'Copied';
    toast.textContent = 'Install commands copied';
    toast.classList.add('show');
    window.setTimeout(() => toast.classList.remove('show'), 1800);
    window.setTimeout(() => { copyButton.textContent = 'Copy'; }, 1800);
  } catch {
    toast.textContent = 'Copy unavailable — select the commands to copy';
    toast.classList.add('show');
    window.setTimeout(() => toast.classList.remove('show'), 2600);
  }
});
