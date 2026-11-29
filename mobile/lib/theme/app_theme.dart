import 'package:flutter/cupertino.dart';
import 'package:flutter/material.dart';

import 'tokens.dart';

/// Светлая тема приложения на токенах TL2.
ThemeData buildAppTheme() {
  final scheme = ColorScheme.fromSeed(
    seedColor: AppColors.brand,
    brightness: Brightness.light,
  ).copyWith(
    primary: AppColors.dark,
    onPrimary: Colors.white,
    secondary: AppColors.brand,
    error: AppColors.fail,
    surface: AppColors.surface,
    onSurface: AppColors.text,
  );
  final base = ThemeData(
    useMaterial3: true,
    colorScheme: scheme,
    fontFamily: AppText.family,
    scaffoldBackgroundColor: AppColors.background,
    splashFactory: InkSparkle.splashFactory,
  );
  return base.copyWith(
    textTheme: base.textTheme.apply(bodyColor: AppColors.text, displayColor: AppColors.heading, fontFamily: AppText.family),
    dividerTheme: const DividerThemeData(color: AppColors.divider, thickness: 1, space: 1),
    cardTheme: CardThemeData(
      color: AppColors.surface,
      elevation: 0,
      margin: EdgeInsets.zero,
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(AppRadii.card)),
    ),
    filledButtonTheme: FilledButtonThemeData(
      style: FilledButton.styleFrom(
        backgroundColor: AppColors.dark,
        foregroundColor: Colors.white,
        minimumSize: const Size.fromHeight(56),
        textStyle: AppText.button,
        shape: const StadiumBorder(),
      ),
    ),
    outlinedButtonTheme: OutlinedButtonThemeData(
      style: OutlinedButton.styleFrom(
        foregroundColor: AppColors.text,
        minimumSize: const Size.fromHeight(56),
        textStyle: AppText.button,
        side: const BorderSide(color: AppColors.line2),
        shape: const StadiumBorder(),
      ),
    ),
    inputDecorationTheme: InputDecorationTheme(
      filled: true,
      fillColor: AppColors.surface,
      contentPadding: const EdgeInsets.symmetric(horizontal: 16, vertical: 16),
      hintStyle: AppText.body.copyWith(color: AppColors.text3),
      border: OutlineInputBorder(borderRadius: BorderRadius.circular(AppRadii.base), borderSide: const BorderSide(color: AppColors.line2)),
      enabledBorder: OutlineInputBorder(borderRadius: BorderRadius.circular(AppRadii.base), borderSide: const BorderSide(color: AppColors.line2)),
      focusedBorder: OutlineInputBorder(borderRadius: BorderRadius.circular(AppRadii.base), borderSide: const BorderSide(color: AppColors.focus, width: 1.5)),
    ),
    snackBarTheme: const SnackBarThemeData(
      behavior: SnackBarBehavior.floating,
      backgroundColor: AppColors.dark,
      insetPadding: EdgeInsets.fromLTRB(AppSpacing.gutter, 5, AppSpacing.gutter, AppSpacing.tabBarHeight + AppSpacing.tabBarBottomGap + 8),
    ),
    pageTransitionsTheme: const PageTransitionsTheme(builders: {
      TargetPlatform.android: CupertinoPageTransitionsBuilder(),
      TargetPlatform.iOS: CupertinoPageTransitionsBuilder(),
    }),
  );
}
