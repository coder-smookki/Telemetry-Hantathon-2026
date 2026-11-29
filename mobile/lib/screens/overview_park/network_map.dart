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
class NetworkMap extends StatelessWidget {
  const NetworkMap({super.key, this.lines = const [], this.vehicles = const [], this.height = 240, this.onVehicleTap});
  final List<MapLine> lines;
  final List<MapVehicle> vehicles;
  final double height;
  final ValueChanged<String>? onVehicleTap;

  static const _kazan = ll.LatLng(55.7963, 49.1088);

  @override
  Widget build(BuildContext context) {
    final points = [for (final l in lines) ...l.points, for (final v in vehicles) v.pos].map(_ll).toList();
    final fit = points.length >= 2 ? CameraFit.coordinates(coordinates: points, padding: const EdgeInsets.all(24), maxZoom: 16) : null;
    return ClipRRect(
      borderRadius: BorderRadius.circular(AppRadii.base + 4),
      child: SizedBox(
        height: height,
        child: FlutterMap(
          key: ValueKey(Object.hashAll([lines.length, vehicles.length, if (points.isNotEmpty) points.first])),
          options: MapOptions(
            initialCenter: points.isEmpty ? _kazan : points.first,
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
