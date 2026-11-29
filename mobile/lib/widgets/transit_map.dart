import 'package:flutter/material.dart';
import 'package:flutter_map/flutter_map.dart';
import 'package:latlong2/latlong.dart' as ll;

import '../data/models.dart' as m;
import '../theme/tokens.dart';

/// Маркер ТС с подписью.
class MapVehicle {
  const MapVehicle({required this.id, required this.label, required this.pos, this.stale = false, this.alert = false});
  final String id;
  final String label;
  final m.LatLon pos;
  final bool stale;
  final bool alert;
}

/// Остановка на карте.
class MapStop {
  const MapStop({required this.pos, required this.name, this.checkpoint = false});
  final m.LatLon pos;
  final String name;
  final bool checkpoint;
}

ll.LatLng _ll(m.LatLon p) => ll.LatLng(p.lat, p.lon);

/// Карта на flutter_map: OSM с атрибуцией, трасса плана, факт, участок схода, остановки и ТС.
class TransitMap extends StatelessWidget {
  const TransitMap({super.key, this.route = const [], this.fact = const [], this.deviation = const [], this.stops = const [], this.vehicles = const [], this.height = 260, this.onVehicleTap, this.interactive = true});
  final List<m.LatLon> route;
  final List<m.LatLon> fact;
  final List<m.LatLon> deviation;
  final List<MapStop> stops;
  final List<MapVehicle> vehicles;
  final double height;
  final ValueChanged<String>? onVehicleTap;
  final bool interactive;

  static const _kazan = ll.LatLng(55.7963, 49.1088);

  @override
  Widget build(BuildContext context) {
    final points = [...route, ...fact, ...vehicles.map((v) => v.pos)].map(_ll).toList();
    final fit = points.length >= 2 ? CameraFit.coordinates(coordinates: points, padding: const EdgeInsets.all(28)) : null;
    return ClipRRect(
      borderRadius: BorderRadius.circular(AppRadii.base + 4),
      child: SizedBox(
        height: height,
        child: FlutterMap(
          options: MapOptions(
            initialCenter: points.isEmpty ? _kazan : points.first,
            initialZoom: 13,
            initialCameraFit: fit,
            backgroundColor: AppColors.mapBg,
            interactionOptions: InteractionOptions(flags: interactive ? InteractiveFlag.all & ~InteractiveFlag.rotate : InteractiveFlag.none),
          ),
          children: [
            TileLayer(urlTemplate: 'https://tile.openstreetmap.org/{z}/{x}/{y}.png', userAgentPackageName: 'ru.transitlab.transit_lab', maxZoom: 19),
            PolylineLayer(polylines: [
              if (route.length >= 2) Polyline(points: route.map(_ll).toList(), color: AppColors.planLine, strokeWidth: 6),
              if (fact.length >= 2) Polyline(points: fact.map(_ll).toList(), color: AppColors.fact, strokeWidth: 3.5),
              if (deviation.length >= 2) Polyline(points: deviation.map(_ll).toList(), color: AppColors.brand, strokeWidth: 5, borderColor: const Color(0x55ED1C24), borderStrokeWidth: 6),
            ]),
            MarkerLayer(markers: [
              for (final s in stops)
                Marker(
                  point: _ll(s.pos),
                  width: 14,
                  height: 14,
                  child: Tooltip(message: s.name, child: DecoratedBox(decoration: BoxDecoration(color: Colors.white, shape: BoxShape.circle, border: Border.all(color: s.checkpoint ? AppColors.dark : AppColors.plan, width: 3)))),
                ),
              for (final v in vehicles)
                Marker(
                  point: _ll(v.pos),
                  width: 64,
                  height: 26,
                  child: GestureDetector(
                    onTap: onVehicleTap == null ? null : () => onVehicleTap!(v.id),
                    child: Center(
                      child: Container(
                        padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 3),
                        decoration: BoxDecoration(color: v.alert ? AppColors.accent : (v.stale ? AppColors.inputBorder : AppColors.dark), borderRadius: BorderRadius.circular(8)),
                        child: Text(v.label, maxLines: 1, style: AppText.small.copyWith(color: Colors.white, fontSize: 11, fontWeight: FontWeight.w700)),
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
