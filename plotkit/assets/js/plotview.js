/* Plot kit: the frequency view shared by the spectrum and the waterfall (port of SatWebReceiver plotView.ts).
 *
 * A PlotView holds the zoom (factor >= 1 and the position of the window inside the span: 0 the lower edge, 1 the
 * upper, 0.5 centred) and a pan in hertz. It is a mutable object read by the drawing loops at the display rate, so
 * a drag does not touch the DOM at each pointer move; `version` changes with every change.
 *
 *   var v = new AB.PlotView();   v.setZoom(2, 0.5);   AB.viewWindow({startHz, endHz}, v) -> {startHz, endHz}
 */
(function (g) {
  "use strict";
  var AB = (g.AB = g.AB || {});

  // zoomWindow is 1/factor of the full window, placed by position.
  function zoomWindow(full, factor, position) {
    var f = Math.max(1, factor);
    var span = (full.endHz - full.startHz) / f;
    var free = full.endHz - full.startHz - span;
    var start = full.startHz + Math.min(1, Math.max(0, position)) * free;
    return { startHz: start, endHz: start + span };
  }

  function PlotView() {
    this.factor = 1;
    this.position = 0.5;
    this.panHz = 0;
    this.version = 0;
  }
  PlotView.prototype.setZoom = function (factor, position) {
    var f = Math.max(1, factor);
    var p = Math.min(1, Math.max(0, position == null ? this.position : position));
    if (f === this.factor && p === this.position) return;
    this.factor = f;
    this.position = f === 1 ? 0.5 : p;
    this.version++;
  };
  PlotView.prototype.setPan = function (hz) {
    if (hz === this.panHz) return;
    this.panHz = hz;
    this.version++;
  };

  // viewWindow is the window the plots show: the receiver window moved by the pan, then zoomed.
  function viewWindow(full, view) {
    if (!full) return null;
    var moved = { startHz: full.startHz + view.panHz, endHz: full.endHz + view.panHz };
    return zoomWindow(moved, view.factor, view.position);
  }

  AB.PlotView = PlotView;
  AB.viewWindow = viewWindow;
  AB.zoomWindow = zoomWindow;
})(window);
