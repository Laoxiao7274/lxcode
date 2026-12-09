# Keep line numbers & source file names for readable production crash stacks
-keepattributes SourceFile,LineNumberTable
-renamesourcefileattribute SourceFile

# Keep Android Activity / Application / View components & custom models
-keep class com.moyunteng.lxcode.remote.model.** { *; }

# ZXing Embedded barcode scanner
-keep class com.journeyapps.barcodescanner.** { *; }
-keep class com.google.zxing.** { *; }

# OkHttp optional platform integrations (not present on Android)
-dontwarn okhttp3.**
-dontwarn okio.**
-dontwarn javax.annotation.**
-dontwarn org.conscrypt.**
-dontwarn org.bouncycastle.**
-dontwarn org.openjsse.**
