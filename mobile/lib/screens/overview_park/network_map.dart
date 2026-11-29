import 'package:flutter/material.dart';
import 'package:flutter_map/flutter_map.dart';
import 'package:latlong2/latlong.dart' as ll;

import '../../data/models.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/transit_map.dart' show MapVehicle;

/// Линия на карте сети: трасса маршрута, участок схода или фон других маршрутов.
class MapLine {
  const MapLine({required this.points, required this.color, this.width = 4, this.dashed = false});
  final List<LatLon> points;
  final Color color;
  final double width;
  final bool dashed;
}

ll.LatLng _ll(LatLon p) => ll.LatLng(p.lat, p.lon);

/// Карта сети с несколькими линиями и подписанными маркерами ТС.
/// Перемещение одним пальцем отключено, чтобы карта не мешала прокрутке страницы;
/// масштаб и сдвиг - двумя пальцами или двойным касанием.
class NetworkMap extends StatefulWidget {
  const NetworkMap({super.key, this.lines = const [], this.vehicles = const [], this.height = 240, this.onVehicleTap});
  final List<MapLine> lines;
  final List<MapVehicle> vehicles;
  final double height;
  final ValueChanged<String>? onVehicleTap;

  @override
  State<NetworkMap> createState() => _NetworkMapState();
}

/// Карта создаётся один раз: при пересоздании по ключу подложка OpenStreetMap не успевала загрузиться.
/// При смене состава линий и ТС камера подгоняется заново через контроллер.
class _NetworkMapState extends State<NetworkMap> {
  static const _center = ll.LatLng(61.0042, 69.0019);
  final _controller = MapController();
  bool _ready = false;

  List<MapLine> get lines => widget.lines;
  List<MapVehicle> get vehicles => widget.vehicles;
  ValueChanged<String>? get onVehicleTap => widget.onVehicleTap;

  /// Состав карты в числах: линии, ТС и первая точка первой линии.
  static String _shapeKey(NetworkMap w) {
    final first = w.lines.isNotEmpty && w.lines.first.points.isNotEmpty ? w.lines.first.points.first : null;
    return '${w.lines.length}/${w.vehicles.length}/${first?.lat.toStringAsFixed(4)}/${first?.lon.toStringAsFixed(4)}';
  }

  CameraFit? _fit() {
    final points = [for (final l in lines) ...l.points, for (final v in vehicles) v.pos].map(_ll).toList();
    return points.length >= 2 ? CameraFit.coordinates(coordinates: points, padding: const EdgeInsets.all(24), maxZoom: 16) : null;
  }

  @override
  void didUpdateWidget(NetworkMap old) {
    super.didUpdateWidget(old);
    final fit = _fit();
    if (_ready && fit != null && _shapeKey(old) != _shapeKey(widget)) _controller.fitCamera(fit);
  }

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final points = [for (final l in lines) ...l.points, for (final v in vehicles) v.pos].map(_ll).toList();
    final fit = _fit();
    return ClipRRect(
      borderRadius: BorderRadius.circular(AppRadii.base + 4),
      child: SizedBox(
        height: widget.height,
        child: FlutterMap(
          mapController: _controller,
          options: MapOptions(
            onMapReady: () => _ready = true,
            initialCenter: points.isEmpty ? _center : points.first,
            initialZoom: 12,
            initialCameraFit: fit,
            backgroundColor: AppColors.mapBg,
            interactionOptions: const InteractionOptions(flags: InteractiveFlag.pinchZoom | InteractiveFlag.pinchMove | InteractiveFlag.doubleTapZoom),
          ),
          children: [
            TileLayer(urlTemplate: 'https://tile.openstreetmap.org/{z}/{x}/{y}.png', userAgentPackageName: 'ru.transitlab.transit_lab', maxZoom: 19),
            PolylineLayer(polylines: [
              for (final l in lines)
                if (l.points.length >= 2)
                  Polyline(
                    points: l.points.map(_ll).toList(),
                    color: l.color,
                    strokeWidth: l.width,
                    pattern: l.dashed ? StrokePattern.dashed(segments: const [8, 6]) : const StrokePattern.solid(),
                  ),
            ]),
            MarkerLayer(markers: [
              for (final v in vehicles)
                Marker(
                  point: _ll(v.pos),
                  width: 120,
                  height: 26,
                  child: GestureDetector(
                    onTap: onVehicleTap == null ? null : () => onVehicleTap!(v.id),
                    child: Center(
                      child: Container(
                        padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 3),
                        decoration: BoxDecoration(
                          color: v.alert ? AppColors.accent : (v.stale ? AppColors.inputBorder : AppColors.dark),
                          borderRadius: BorderRadius.circular(8),
                          border: Border.all(color: Colors.white, width: 1.5),
                        ),
                        child: Text(v.label, maxLines: 1, textScaler: TextScaler.noScaling, style: AppText.small.copyWith(color: Colors.white, fontSize: 11, fontWeight: FontWeight.w700)),
                      ),
                    ),
                  ),
                ),
            ]),
            const SimpleAttributionWidget(source: Text('OpenStreetMap')),
          ],
        ),
      ),
    );
  }
}

/// Пункт легенды карты: значок из assets/icons и подпись.
class LegendItem {
  const LegendItem(this.icon, this.label);
  final String icon;
  final String label;
}

/// Легенда карты, переносится на несколько строк на узких экранах.
class MapLegend extends StatelessWidget {
  const MapLegend({super.key, required this.items});
  final List<LegendItem> items;
  @override
  Widget build(BuildContext context) => Wrap(
        spacing: 14,
        runSpacing: 8,
        children: [
          for (final i in items)
            Row(mainAxisSize: MainAxisSize.min, children: [
              AppIcon(i.icon, size: 18),
              const SizedBox(width: 6),
              Flexible(child: Text(i.label, style: AppText.small.copyWith(color: AppColors.text))),
            ]),
        ],
      );
}
