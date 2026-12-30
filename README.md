# Prizmap

Tesla'nın kendi haritasında ZES, Trugo, Eşarj ve diğer şarj ağı işletmecilerinin istasyonlarını gösterir.

<img src="docs/harita.jpg" alt="Tesla haritasında şarj istasyonları" width="700">

- İstasyonları haritada firma logolarıyla görebilirsin.
- Bir istasyona dokunduğunda şarj gücü, kWh fiyatı ve boş soket olup olmadığı görüntülenir.
- "Yakındaki Şarj Yeri" listesinde tüm firmaların istasyonları yer alır. Haritayı kaydırdığında liste de görüntülediğin bölgeye göre güncellenir.
- Hızlı şarj istasyonuna rota oluşturduğunda Tesla, yol boyunca bataryayı şarja hazırlar.

Tesla'nın sistem dosyalarında herhangi bir değişiklik yapılmaz. Aracı yeniden başlattığında ekran eski hâline döner.

> **Uyarı:** Bu proje Tesla tarafından geliştirilmemiştir ve resmî bir Tesla ürünü değildir. Root erişimi gerektirir ve aracın ekran yazılımına müdahale eder. Bu nedenle ekran donabilir veya yeniden başlayabilir; aracın garantisi de etkilenebilir. Kurulum ve kullanımın sorumluluğu tamamen sana aittir. Yalnızca kendi aracına ve araç park hâlindeyken kur.

## Gerekenler

- Araca root yetkisiyle SSH erişimi
- 2026.2 veya daha yeni bir araç yazılımı

Araç yazılımın uyumlu değilse program herhangi bir değişiklik yapmadan durur. Önceki sürüm, 2026.2.9.1 yüklü bir araçta çalıştırılarak test edildi. Diğer yazılım sürümleri henüz denenmedi.

> **2026.44.1 notu:** 44.1'de harita pinlerinin görünmesi için `FEATURE_enableChargerTile` kapatılmalıdır: `/usr/local/bin/sdv FEATURE_enableChargerTile false`. Bu ayar QtCar yeniden başlatıldığında sıfırlanabilir; her QtCar restart sonrası tekrar uygulanmalıdır.

## Kurulum

1. [Releases](../../releases) sayfasından `charge-bridge.tar.gz` dosyasını indir ve araca kopyala:

   ```
   scp charge-bridge.tar.gz root@ARAÇ_IP:/home/
   ```

2. Araç P konumundayken SSH ile bağlan ve şu komutları çalıştır:

   ```
   cd /home && tar xzf charge-bridge.tar.gz
   bash /home/charge-bridge/charge.sh start
   ```

3. Yaklaşık iki dakika bekledikten sonra programın durumunu kontrol et:

   ```
   bash /home/charge-bridge/charge.sh status
   ```

   Çıktıda `hook in interface: yes` yazıyorsa kurulum tamamlanmıştır.

| Komut | Açıklama |
|---|---|
| `charge.sh start` | Kurulumu yapar ve programı başlatır. |
| `charge.sh status` | Programın çalışıp çalışmadığını gösterir. |
| `charge.sh remove` | Programı kaldırır. |

**Araç yeniden başlatılırsa:** Program otomatik olarak başlamaz. Yeniden etkinleştirmek için `start` komutunu çalıştır.

**Güncelleme:** Yeni paketi mevcut dosyaların üzerine çıkart, ekranı yeniden başlat ve ardından `start` komutunu çalıştır.

**Dikkat:** Program çalışırken `xpin exceptions list` komutunu çalıştırma ve `/sys/kernel/security/xpin/exceptions` dosyasını açıp okuma. Bu işlemler sistemin çökmesine neden olabilir. `xpin exceptions clear` komutunu da kullanma; bu komut aracın kendi izinlerini de siler.

## Nasıl çalışır?

| Dosya | Görevi |
|---|---|
| `charge-bridge` | Soket, fiyat ve doluluk bilgilerini indirir. |
| `charge-inject` | `charge-hook.so` dosyasını `ptrace` ve `dlopen` kullanarak çalışan arayüze (`QtCar`) yükler. |
| `charge-hook.so` | İstasyonları haritaya ekler. |
| `charge.sh` | Kurulum ve kaldırma işlemlerini yönetir. |
| `epdk_list.json`, `epdk_seed.json` | Paketle birlikte gelen istasyon ve fiyat verilerini içerir. |
| `logos.json`, `charge_logos/` | Şarj ağı işletmecilerinin logolarını içerir. |

Bu dosyalar Releases sayfasındaki `charge-bridge.tar.gz` paketinde bulunur. Programların kaynak kodları ise `src/` klasöründedir:

| Dosya / Klasör | Derlenen program |
|---|---|
| `src/hook/hook.cpp` | `charge-hook.so` |
| `src/hook/inject.c` | `charge-inject` |
| `src/bridge/` | `charge-bridge` |

`charge-hook.so` dosyası, `mount --bind` kullanılarak `/usr/tesla/UI/apps/ChargeBridge/` klasörüne bağlanır. XPin'de yalnızca bu pakete ait dosyalar için izin tanımlanır.

### Kaynak kodundan derleme

Derleme için Docker ve Go 1.24 veya daha yeni bir sürüm gerekir.

Aşağıdaki komutu çalıştır:

```
src/build.sh
```

Komut, programları `charge-bridge/` klasörüne derler ve `charge-bridge.tar.gz` paketini oluşturur.

<details>
<summary>Kullanılan arayüz fonksiyonları</summary>

Adresler `libQtCarGUI.so.1.0.0` dosyasından alınmıştır ve yalnızca referans amaçlıdır. Program, fonksiyonları çalışma sırasında isimlerine göre bulur.

| Fonksiyon | 2026.2.9.1 | Görevi |
|---|---|---|
| `CachedKnownPlacesList::deserialize` | `0x32e11a0` | Eklediğimiz istasyonları listeye dahil eder. |
| `ChargerUsabilityModel::updateStatusForIDs` | `0x3367b20` | Eklediğimiz istasyonların Tesla tarafından ayrıca sorgulanmasını önler. |
| `ChargerUsabilityModel::requestData` | `0x33687d0` | Doluluk ve fiyat bilgilerini dakikada bir yeniler. |
| `DestinationChargerAvailabilityMarker::updateAvailability` | `0x335fb60` | Haritadaki iğnenin hangi istasyona ait olduğunu belirler. |
| `DestinationChargerAvailabilityMarker::draw` | `0x335de90` | İğnenin üzerine firma logosunu çizer. |
| `DestinationChargerAvailabilityMarker::drawSelected` | `0x335e710` | Seçili iğnenin üzerine firma logosunu çizer. |
| `NativeMapView::dragged` | `0x3395640` | Haritanın kullanıcı tarafından kaydırıldığını algılar. |
| `NativeMapView::mapReleased` | `0x338c260` | Kullanıcı parmağını ekrandan çektikten 1,6 saniye sonra listeyi yeniler. |
| `LocationSearchController::setSearchCenterByTrackingMode` | `0x2fa6c40` | Arama denetleyicisini bulur. |
| `LocationSearchController::chargerSearch` | `0x2fa8d60` | Haritanın kaydırıldığı bölgede yeniden arama yapar. |
| `NavigationWindow::fitLocationsForChargerSearch` | `0x31b9c40` | Liste yenilenirken haritanın otomatik olarak yakınlaşmasını önler. |
| `NativeMapView::setVisualCenter` | `0x3394490` | Liste yenilenirken haritanın konumunun değişmesini önler. |

Hook tarafından doğrudan çağrılan fonksiyonlar:

| Fonksiyon | 2026.2.9.1 |
|---|---|
| `CachedKnownPlacesList::load` | `0x32d6e80` |
| `ChargerUsabilityModel::parseResponse` | `0x3368890` |
| `ChargerUsabilityModel::instance` | `0x3367040` |
| `DestinationChargersList::instance` | `0x3247ec0` |
| `LocationSearchController::redoSearch` | `0x2fac180` |
| `LocationSearchController::isVisible` | `0x2fa1710` |

</details>

## Veri kaynakları

- [EPDK](https://www.epdk.gov.tr): İstasyon, fiyat ve doluluk bilgileri.

Firma adları ve logoları ilgili sahiplerine aittir ve yalnızca istasyonları tanıtmak amacıyla kullanılır. Tesla, Tesla, Inc.'in tescilli markasıdır.

## Lisans

Kod, [MIT lisansı](LICENSE) kapsamında yayımlanır. İstasyon verileri ve firma logoları bu lisansa dahil değildir.
