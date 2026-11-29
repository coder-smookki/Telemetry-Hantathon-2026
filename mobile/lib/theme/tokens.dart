import 'package:flutter/material.dart';

/// Цвета дизайна TL2 (product/web/src/styles/app.css).
abstract final class AppColors {
  static const text = Color(0xFF222222);
  static const heading = Color(0xFF202020);
  static const text2 = Color(0xFF595959);
  static const text3 = Color(0x66222222);
  static const surface = Color(0xFFFFFFFF);
  static const background = Color(0xFFF7F7F7);
  static const subtle = Color(0xFFF3F3F3);
  static const row = Color(0xFFF7F7F7);
  static const dark = Color(0xFF222222);
  static const line = Color(0x1A222222);
  static const line2 = Color(0x29222222);
  static const line3 = Color(0x14222222);
  static const divider = Color(0xFFE4E4E0);
  static const inputBorder = Color(0xFF8C8C8C);
  static const brand = Color(0xFFED1C24);
  static const accent = Color(0xFFC4232F);
  static const pass = Color(0xFF236B50);
  static const passBg = Color(0x2900AE98);
  static const fail = Color(0xFFC4232F);
  static const failBg = Color(0x1FED1C24);
  static const danger = Color(0xFFB93645);
  static const noticeDanger = Color(0xFFFDECEE);
  static const warn = Color(0xFF8A5A00);
  static const warnBg = Color(0x47FBAB18);
  static const warnTile = Color(0xFFFFC865);
  static const infoBg = Color(0x7396C1E8);
  static const notice = Color(0xFFEAF2FB);
  static const staleBg = Color(0xFFEDEDED);
  static const sandboxBg = Color(0xFFEEE9FF);
  static const sandbox = Color(0xFF4B2EB8);
  static const plan = Color(0xFF175CD3);
  static const planLine = Color(0xFF7FA6EA);
  static const fact = Color(0xFF007A6B);
  static const mapBg = Color(0xFFE8EDEB);
  static const focus = Color(0xFF1A56DB);
  static const glow = Color(0xFFFBD5D8);
}

/// Радиусы скругления.
abstract final class AppRadii {
  static const panel = 28.0;
  static const card = 24.0;
  static const base = 16.0;
  static const small = 12.0;
  static const pill = 999.0;
}

/// Отступы и размеры каркаса экрана.
abstract final class AppSpacing {
  static const gutter = 16.0;
  static const gap = 12.0;
  static const section = 20.0;
  static const maxContentWidth = 640.0;
  static const tabBarHeight = 68.0;
  static const tabBarBottomGap = 12.0;
}

/// Тени карточек и нижней панели.
abstract final class AppShadows {
  static const card = [BoxShadow(color: Color(0x0F222222), blurRadius: 24, offset: Offset(0, 8))];
  static const tabBar = [BoxShadow(color: Color(0x33222222), blurRadius: 24, offset: Offset(0, 10))];
  static const button = [BoxShadow(color: Color(0x14222222), blurRadius: 12, offset: Offset(0, 4))];
}

/// Начертания шрифта Wix Madefor Display.
abstract final class AppText {
  static const family = 'WixMadeforDisplay';
  static const display = TextStyle(fontFamily: family, fontSize: 30, height: 1.15, fontWeight: FontWeight.w600, color: AppColors.heading, letterSpacing: -0.3);
  static const kpi = TextStyle(fontFamily: family, fontSize: 52, height: 1.0, fontWeight: FontWeight.w500, color: AppColors.heading, letterSpacing: -1);
  static const title = TextStyle(fontFamily: family, fontSize: 22, height: 1.2, fontWeight: FontWeight.w600, color: AppColors.heading);
  static const subtitle = TextStyle(fontFamily: family, fontSize: 17, height: 1.3, fontWeight: FontWeight.w600, color: AppColors.heading);
  static const body = TextStyle(fontFamily: family, fontSize: 15, height: 1.35, fontWeight: FontWeight.w400, color: AppColors.text);
  static const bodyStrong = TextStyle(fontFamily: family, fontSize: 15, height: 1.35, fontWeight: FontWeight.w600, color: AppColors.text);
  static const caption = TextStyle(fontFamily: family, fontSize: 13, height: 1.3, fontWeight: FontWeight.w400, color: AppColors.text2);
  static const small = TextStyle(fontFamily: family, fontSize: 12, height: 1.25, fontWeight: FontWeight.w500, color: AppColors.text2);
  static const button = TextStyle(fontFamily: family, fontSize: 16, height: 1.2, fontWeight: FontWeight.w600);
}
