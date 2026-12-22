(function () {
  const badge = document.getElementById("wasmStatus");
  const term = document.getElementById("terminalOut");
  const eventsBadge = document.getElementById("eventsBadge");
  const bwEl = document.getElementById("bwMbps");
  const propEl = document.getElementById("propMs");
  const qEl = document.getElementById("qPkts");
  const aqmEl = document.getElementById("aqm");
  const lossEl = document.getElementById("lossPct");
  const udpEl = document.getElementById("udpFlow");

  const presets = {
    bloat: { bw: 10, prop: 15, q: 120, aqm: "droptail", loss: 0, udp: "false" },
    red: { bw: 10, prop: 15, q: 20, aqm: "red", loss: 0, udp: "false" },
    udp: { bw: 10, prop: 15, q: 32, aqm: "droptail", loss: 0, udp: "true" },
    lossy: { bw: 25, prop: 20, q: 48, aqm: "droptail", loss: 2.0, udp: "false" }
  };

  document.querySelectorAll("[data-preset]").forEach((btn) => {
    btn.addEventListener("click", () => {
      const p = presets[btn.dataset.preset];
      if (!p) return;
      bwEl.value = String(p.bw);
      propEl.value = String(p.prop);
      qEl.value = String(p.q);
      aqmEl.value = p.aqm;
      lossEl.value = String(p.loss);
      udpEl.value = p.udp;
      runSim();
    });
  });

  function runSim() {
    if (typeof window.jmjDemoDispatch !== "function") return;
    const res = JSON.parse(window.jmjDemoDispatch(JSON.stringify({
      bottleneck_mbps: parseFloat(bwEl.value || "10"),
      propagation_ms: parseFloat(propEl.value || "15"),
      queue_limit_pkts: parseInt(qEl.value || "32", 10),
      aqm: aqmEl.value,
      loss_rate_pct: parseFloat(lossEl.value || "0"),
      add_udp_burst_flow: udpEl.value === "true"
    })));

    if (res.error || !res.report) {
      eventsBadge.textContent = "Error";
      term.textContent = "net-network-modeller: " + (res.error || "failed");
      return;
    }

    const r = res.report;
    eventsBadge.textContent = r.events_processed + " events";
    term.textContent = r.formatted_summary;

    document.getElementById("mFair").textContent = r.jains_fairness_index.toFixed(3);
    const wan = (r.links || []).find((l) => l.id === "wan-bottleneck") || (r.links || [])[0];
    document.getElementById("mUtil").textContent = wan ? (wan.utilization_pct.toFixed(1) + "%") : "—";
    document.getElementById("mDrops").textContent = wan ? wan.queue_drops : 0;
    const f0 = (r.flows || [])[0];
    document.getElementById("mRTT").textContent = f0 ? (f0.p95_rtt_ms.toFixed(1) + " ms") : "—";
  }

  document.getElementById("simBtn").addEventListener("click", runSim);

  async function bootWasm() {
    try {
      const go = new Go();
      const result = await WebAssembly.instantiateStreaming(fetch("./demo.wasm"), go.importObject);
      go.run(result.instance);
      badge.textContent = "Go 1.27 WASM Active";
      badge.classList.add("ready");
      runSim();
    } catch (err) {
      badge.textContent = "WASM Load Failed";
      term.textContent = "Unable to load demo.wasm: " + err.message;
    }
  }

  bootWasm();
})();
