(function () {
  // Vue app for Subscription page
  const el = document.getElementById('subscription-data');
  if (!el) return;
  const data = {
    sId: el.getAttribute('data-sid') || '',
    subUrl: el.getAttribute('data-sub-url') || '',
    subJsonUrl: el.getAttribute('data-subjson-url') || '',
    subClashUrl: el.getAttribute('data-subclash-url') || '',
    download: el.getAttribute('data-download') || '',
    upload: el.getAttribute('data-upload') || '',
    total: el.getAttribute('data-total') || '',
    remained: el.getAttribute('data-remained') || '',
    expireMs: (parseInt(el.getAttribute('data-expire') || '0', 10) || 0) * 1000,
    validityStart: Number(el.getAttribute('data-validity-start')) || 0,
    wireguardDays: Number(el.getAttribute('data-wireguard-days')) || 0,
    lastOnlineMs: (parseInt(el.getAttribute('data-lastonline') || '0', 10) || 0),
    downloadByte: parseInt(el.getAttribute('data-downloadbyte') || '0', 10) || 0,
    uploadByte: parseInt(el.getAttribute('data-uploadbyte') || '0', 10) || 0,
    totalByte: parseInt(el.getAttribute('data-totalbyte') || '0', 10) || 0,
  };

  function copy(text) {
    ClipboardManager.copyText(text).then(ok => {
      const messageType = ok ? 'success' : 'error';
      Vue.prototype.$message[messageType](ok ? el.dataset.copied : el.dataset.copyFailed);
    });
  }

  function open(url) {
    window.location.href = url;
  }

  function configCanvas(event) {
    return event.currentTarget.closest('.subscription-config').querySelector('.subscription-config-qr');
  }

  function qrBlob(canvas) {
    return new Promise((resolve, reject) => {
      canvas.toBlob(blob => blob ? resolve(blob) : reject(new Error('PNG rendering failed')), 'image/png');
    });
  }

  const app = new Vue({
    delimiters: ['[[', ']]'],
    el: '#app',
    data: {
      themeSwitcher,
      app: data,
      now: Date.now(),
      viewportWidth: (typeof window !== 'undefined' ? window.innerWidth : 1024),
    },
    async mounted() {
      for (const section of document.querySelectorAll('.subscription-config')) {
        const canvas = section.querySelector('.subscription-config-qr');
        const value = section.querySelector('.subscription-config-value').textContent;
        try {
          new QRious({ element: canvas, value, size: 420, padding: 18, level: 'L' });
          canvas.dataset.ready = 'true';
        } catch (error) {
          canvas.hidden = true;
        }
      }
      this._onResize = () => { this.viewportWidth = window.innerWidth; };
      window.addEventListener('resize', this._onResize);
      this._clock = setInterval(() => { this.now = Date.now(); }, 60000);
    },
    beforeDestroy() {
      if (this._onResize) window.removeEventListener('resize', this._onResize);
      clearInterval(this._clock);
    },
    computed: {
      lastActivity() {
        return IntlUtil.formatActivityTime(this.app.lastOnlineMs, this.now, 'fa-IR');
      },
      isMobile() {
        return this.viewportWidth < 576;
      },
      isUnlimited() {
        return !this.app.totalByte;
      },
      remainingBytes() {
        return Math.max(0, this.app.totalByte - this.app.uploadByte - this.app.downloadByte);
      },
      lowTraffic() {
        return !this.isUnlimited && this.remainingBytes < 5 * 1024 ** 3;
      },
      trafficPercent() {
        if (this.isUnlimited) return 100;
        return Math.min(100, this.remainingBytes / this.app.totalByte * 100);
      },
      validityEnd() {
        return this.app.wireguardDays
          ? (this.app.validityStart > 0 ? this.app.validityStart + this.app.wireguardDays * 86400000 : 0)
          : this.app.expireMs;
      },
      remainingValidity() {
        return Math.max(0, this.validityEnd - this.now);
      },
      remainingDays() {
        return Math.ceil(this.remainingValidity / 86400000);
      },
      lowValidity() {
        return this.validityEnd > 0 && this.remainingDays < 5;
      },
      validityPercent() {
        if (!this.validityEnd) return 100;
        if (!this.remainingValidity) return 0;
        const duration = this.app.wireguardDays
          ? this.app.wireguardDays * 86400000
          : this.app.validityStart > 0 ? this.validityEnd - this.app.validityStart : 0;
        return duration > 0 ? Math.min(100, this.remainingValidity / duration * 100) : null;
      },
      isActive() {
        const now = Date.now();
        const expiryOk = !this.app.expireMs || this.app.expireMs >= now;
        const trafficOk = !this.app.totalByte || (this.app.uploadByte + this.app.downloadByte) <= this.app.totalByte;
        return expiryOk && trafficOk;
      },
      shadowrocketUrl() {
        const rawUrl = this.app.subUrl + '?flag=shadowrocket';
        const base64Url = btoa(rawUrl);
        const remark = encodeURIComponent(this.app.sId || 'Subscription');
        return `shadowrocket://add/sub/${base64Url}?remark=${remark}`;
      },
      v2boxUrl() {
        return `v2box://install-sub?url=${encodeURIComponent(this.app.subUrl)}&name=${encodeURIComponent(this.app.sId)}`;
      },
      streisandUrl() {
        return `streisand://import/${encodeURIComponent(this.app.subUrl)}`;
      },
      v2raytunUrl() {
        return this.app.subUrl;
      },
      npvtunUrl() {
        return this.app.subUrl;
      },
      happUrl() {
        return `happ://add/${this.app.subUrl}`;
      }
    },
    methods: {
      copy,
      open,
      shortDate(timestamp) {
        return IntlUtil.formatShortDate(timestamp, 'fa-IR');
      },
      formatNumber(number) {
        return IntlUtil.formatNumber(number, 'fa-IR');
      },
      copyConfig(event) {
        const section = event.currentTarget.closest('.subscription-config');
        copy(section.querySelector('.subscription-config-value').textContent);
      },
      async exportConfigQR(event, copyImage) {
        try {
          const canvas = configCanvas(event);
          if (!canvas.dataset.ready) throw new Error('QR unavailable');
          if (copyImage) {
            if (!navigator.clipboard?.write || typeof ClipboardItem === 'undefined') {
              throw new Error('Image clipboard unavailable');
            }
            await navigator.clipboard.write([new ClipboardItem({ 'image/png': qrBlob(canvas) })]);
            this.$message.success(el.dataset.copied);
            return;
          }
          const index = Number(canvas.closest('.subscription-config').dataset.configIndex) + 1;
          const link = document.createElement('a');
          link.href = URL.createObjectURL(await qrBlob(canvas));
          link.download = 'config-' + index + '.png';
          link.click();
          setTimeout(() => URL.revokeObjectURL(link.href), 1000);
        } catch (error) {
          this.$message.error(copyImage ? el.dataset.qrCopyFailed : el.dataset.qrDownloadFailed);
        }
      },
    },
  });
})();
