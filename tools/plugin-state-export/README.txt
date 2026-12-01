FL Multitack — расширенная выгрузка данных плагинов

Команда из корня проекта:
  python3 tools/plugin-state-export/export.py "song.flp" "Project Bones" "output-dir"

Нужны Python 3.9+ и Go 1.24+. Команда запускает FL Multitack -inspect для построения
каталога экземпляров. Если каталог уже есть в UTF-8, его можно передать флагом
--inventory; в этом режиме Go не нужен. Выходная папка должна быть новой.

Проверено на FL Studio 21.2.3.4004. Файлы источника читаются без изменений.
Поздние схемы адресов микшера требуют контрольных проектов. Для неизвестных
форматов настройки сохраняются в виде исходных блоков.

Файлы формата и используемые карты:
  https://steinbergmedia.github.io/vst3_dev_portal/pages/Technical%2BDocumentation/Locations%2BFormat/Preset%2BFormat.html
  https://juce.com/tutorials/tutorial_audio_processor_value_tree_state/
  https://github.com/demberto/PyFLP/issues/159
  https://github.com/phierceweb/logicxkit/blob/main/src/logicxkit/logic/README.md
