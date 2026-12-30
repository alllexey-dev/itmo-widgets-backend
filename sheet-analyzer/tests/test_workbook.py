import io
import json
import re
import unittest

import openpyxl

from sheet_analyzer import workbook
from sheet_analyzer.errors import Failure
from tests import fixtures

ORIGINALS = ["Тестов", "Тест Тестович", "Пробная", "Анна Сергеевна", "Образцов", "100001", "100002", "100003", "teacher@example.com", "https://example.com"]


def packed(data=None, tabs=fixtures.TABS):
    return workbook.pack(workbook.load(data or fixtures.roster_xlsx()), tabs, "k1")


def fingerprint(data):
    return workbook.fingerprint(workbook.load(data))


class PseudonymisationTests(unittest.TestCase):
    def test_no_name_isu_email_or_link_survives_in_the_packed_text(self):
        text = packed().text
        for original in ORIGINALS:
            with self.subTest(original=original):
                self.assertNotIn(original, text)
        self.assertIn("student_0001", text)
        self.assertIn("[email]", text)

    def test_no_spelling_of_a_name_in_a_roster_survives(self):
        names = ["ТЕСТОВ ТЕСТ ТЕСТОВИЧ", "ПРОБНАЯ А.С.", "О.П. Образцов", "Образцов-Пробный Олег", "Nguyen Van Test", "Al-Test Omar bin Said",
                 "Тестов Иван (староста)", "O'Test Mary", "тестов пётр", "ПРИМЕРОВ", "Ли", "Тест кызы Проба", "Şahin Örnek", "Примеров Пётр 2"]
        for header in ("ФИО", "Фамилия, имя", "Student name"):
            wb = openpyxl.Workbook()
            ws = wb.active
            ws.append([header, "ДЗ 1", "Комментарий"])
            for name in names:
                ws.append([name, 5, "Лист принят"])
            buffer = io.BytesIO()
            wb.save(buffer)
            result = packed(buffer.getvalue(), [])
            for name in names:
                with self.subTest(header=header, name=name):
                    self.assertNotRegex(result.text, rf"(?<!\w){re.escape(name)}(?!\w)")
            self.assertEqual(result.identity_columns["Sheet", "A"], "name")
            self.assertIn("Лист принят", result.text)

    def test_names_without_a_roster_header(self):
        for name in ("ТЕСТОВ П.О.", "П. О. ТЕСТОВ", "П.О. Тестов", "ТЕСТОВА АННА ОЛЕГОВНА", "Тестов-Пробный Олег Петрович"):
            self.assertTrue(workbook.looks_like_name(name), name)
        for text in ("ИТОГОВАЯ РАБОТА", "ДОМАШНЕЕ ЗАДАНИЕ", "КОНТРОЛЬНАЯ РАБОТА", "ВЕС ЗАДАНИЯ", "Критерии оценки"):
            self.assertFalse(workbook.looks_like_name(text), text)

        people = ["ТЕСТОВ ПЁТР", "ПРОБНАЯ АННА", "Nguyen Van Proba", "ОБРАЗЦОВ ОЛЕГ", "Smith-Proba John"]
        wb = openpyxl.Workbook()
        ws = wb.active
        ws.append(["Поток 1", "ДОМАШНЕЕ ЗАДАНИЕ"])
        for name in people:
            ws.append([name, 5])
        buffer = io.BytesIO()
        wb.save(buffer)
        text = packed(buffer.getvalue(), []).text
        for name in people:
            self.assertNotIn(name, text)
        self.assertIn("ДОМАШНЕЕ ЗАДАНИЕ", text)

    def test_grading_labels_under_a_name_header_stay(self):
        for text in ("Баллы", "Группа P3115", "M3100", "12"):
            self.assertIsNone(workbook.in_roster(text), text)

    def test_a_visualisation_column_is_no_isu_column(self):
        self.assertIsNone(workbook.KEY_HEADER.search("Visualisation"))
        self.assertIsNone(workbook.KEY_HEADER.search("Графиописание"))
        self.assertTrue(workbook.KEY_HEADER.search("ISU"))

    def test_a_short_surname_leaves_other_words_alone(self):
        wb = openpyxl.Workbook()
        ws = wb.active
        ws.append(["Фамилия", "Лист", '=IF(A2="Ли",1,0)'])
        ws.append(["Ли", "Литература"])
        buffer = io.BytesIO()
        wb.save(buffer)
        book = packed(buffer.getvalue(), []).book["sheets"][0]
        self.assertEqual(book["rows"][1][1][0][1], "student_0001")
        self.assertEqual(book["rows"][1][1][1][1], "Литература")
        self.assertEqual(book["formula_groups"][0]["formula"], '=IF(A2="student_0001",1,0)')

    def test_text_of_a_roster_column_is_hidden_in_formula_fallbacks_too(self):
        wb = openpyxl.Workbook()
        ws = wb.active
        ws.append(["ФИО", "ДЗ"])
        ws.append(['=IFERROR(__xludf.DUMMYFUNCTION("IMPORTRANGE(D1,D2)"),"тестов пётр 7")', 5])
        buffer = io.BytesIO()
        wb.save(buffer)
        text = packed(fixtures.with_cache(buffer.getvalue(), {1: {"A2": "тестов пётр 7"}}), []).text
        self.assertNotIn("тестов", text)
        self.assertIn("[hidden]", text)

    def test_handles_and_phones(self):
        scrub = workbook._Scrubber({})
        for text in ("пишите @test_handle", "t.me/test_handle", "8 (900) 000-00-00", "+7 900 000-00-00", "89000000000", 89000000000):
            with self.subTest(text):
                self.assertNotRegex(str(scrub.text(text)), "test_handle|000")
        self.assertEqual(scrub.text(87.5), 87.5)

    def test_formula_literal_with_a_name_is_pseudonymised_consistently(self):
        result = packed()
        roster = result.book["sheets"][0]
        name_token = next(v for r, values in roster["rows"] if r == 2 for c, v, _ in values if c == "B")
        formula = next(g["formula"] for g in roster["formula_groups"] if g["anchor"] == "I1")
        self.assertEqual(formula, f'=IF(B2="{name_token}",1,0)')

    def test_identity_columns_and_gids(self):
        result = packed()
        self.assertEqual(result.identity_columns[fixtures.ROSTER, "A"], "isu")
        self.assertEqual(result.identity_columns[fixtures.ROSTER, "B"], "name")
        self.assertEqual(result.gids, {fixtures.ROSTER: "1819564669", fixtures.RUBRIC: "42"})

    def test_unknown_tab_has_no_gid(self):
        self.assertEqual(packed(tabs=[]).gids[fixtures.ROSTER], None)

    def test_cached_values_and_formula_groups_are_kept(self):
        roster = packed().book["sheets"][0]
        self.assertIn(dict(anchor="G2", formula="=SUM(C2:F2)", targets=["G2", "G3", "G4"]), roster["formula_groups"])
        row = dict((c, v) for r, values in roster["rows"] if r == 4 for c, v, _ in values)
        self.assertEqual(row["G"], 70)

    def test_native_google_formula_is_grouped_without_its_wrapper(self):
        wb = openpyxl.Workbook()
        ws = wb.active
        ws.append(["ИСУ", "Баллы", "Итог"])
        for r in (2, 3):
            ws.append([100000 + r, r, f'=IFERROR(__xludf.DUMMYFUNCTION("FILTER(B{r}:B{r},B{r}:B{r}>0)"),{r}.0)'])
        buffer = io.BytesIO()
        wb.save(buffer)
        data = fixtures.with_cache(buffer.getvalue(), {1: {"C2": 2, "C3": 3}})
        groups = packed(data, []).book["sheets"][0]["formula_groups"]
        self.assertEqual(len(groups), 1)
        self.assertEqual(groups[0]["formula"], "=FILTER(B2:B2,B2:B2>0)")
        self.assertEqual(groups[0]["targets"], ["C2", "C3"])
        self.assertEqual(groups[0]["excel_wrapper"]["fallback_overrides"], {})

    def test_not_a_workbook_is_rejected(self):
        with self.assertRaises(Failure) as error:
            workbook.load(b"PK\x03\x04 broken")
        self.assertEqual((error.exception.status, error.exception.code), ("rejected", "bad_xlsx"))


class ExcerptTests(unittest.TestCase):
    def book(self, tabs=2, students=60):
        """Tabs with the same people in another order, a total under them and a formula per row."""
        wb = openpyxl.Workbook()
        wb.remove(wb.active)
        for tab in range(tabs):
            ws = wb.create_sheet(f"Tab{tab}")
            ws.append(["ИСУ", "ФИО", "ДЗ", "Итог"])
            for n in range(students):
                who = (n + tab * 7) % students
                ws.append([200000 + who, f"Тестов{chr(1072 + who // 32)}{chr(1072 + who % 32)} Пример", 5, f"=C{n + 2}*2"])
            ws.append([None, "Максимум", 10, f"=C{students + 2}*2"])
        buffer = io.BytesIO()
        wb.save(buffer)
        return packed(buffer.getvalue(), [])

    def test_a_workbook_that_fits_is_sent_whole(self):
        book = self.book()
        self.assertEqual(workbook.excerpt(book, lambda text: True), (book.text, 0))

    def test_the_same_people_stay_on_every_tab_with_headers_and_formulas(self):
        book = self.book()
        text, left_out = workbook.excerpt(book, lambda text: len(text) < len(book.text) // 2)
        part = json.loads(text)
        self.assertGreater(left_out, 0)
        people = []
        for sheet, full in zip(part["sheets"], book.book["sheets"]):
            shown = {row for row, _ in sheet["rows"]}
            people.append({values[1][1] for row, values in sheet["rows"][1:]} - {None})
            self.assertEqual(sheet["rows"][0], full["rows"][0])
            self.assertIn(62, shown)
            for group in sheet["formula_groups"]:
                self.assertIn(group["anchor"], group["targets"])
                for target in group["targets"]:
                    row = int(target[1:])
                    self.assertIn(row, shown)
                    self.assertEqual(workbook.Translator(group["formula"], origin=group["anchor"]).translate_formula(target), f"=C{row}*2")
            hidden = sum(int(b or a) - int(a) + 1 for a, _, b in (r.partition("-") for r in sheet["omitted_student_rows"]))
            self.assertEqual(hidden + len(sheet["rows"]), len(full["rows"]))
        self.assertEqual(people[0], people[1])
        self.assertIn(workbook.EXCERPT, part["limitations"])
        self.assertNotIn(workbook.EXCERPT, book.book["limitations"])

    def test_a_workbook_too_large_without_students_is_refused(self):
        with self.assertRaises(Failure) as error:
            workbook.excerpt(self.book(), lambda text: False)
        self.assertEqual((error.exception.status, error.exception.code), ("too_large", "input_too_large"))


class FingerprintTests(unittest.TestCase):
    def test_stable_when_marks_change(self):
        changed = [(isu, name, hw1 + 1, hw2, 5, 30) for isu, name, hw1, hw2, _, _ in fixtures.STUDENTS]
        self.assertEqual(fingerprint(fixtures.roster_xlsx()), fingerprint(fixtures.roster_xlsx(changed)))

    def test_stable_when_a_student_joins(self):
        more = fixtures.STUDENTS + [(100004, "Новикова Нина Ивановна", 1, 2, None, None)]
        self.assertEqual(fingerprint(fixtures.roster_xlsx()), fingerprint(fixtures.roster_xlsx(more)))

    def test_changes_with_a_header(self):
        self.assertNotEqual(fingerprint(fixtures.roster_xlsx()), fingerprint(fixtures.roster_xlsx(header="Сумма")))

    def test_changes_with_a_formula(self):
        self.assertNotEqual(fingerprint(fixtures.roster_xlsx()), fingerprint(fixtures.roster_xlsx(total="=SUM(C{r}:D{r})")))

    def test_changes_with_a_new_tab(self):
        self.assertNotEqual(fingerprint(fixtures.roster_xlsx()), fingerprint(fixtures.roster_xlsx(extra_tab="Архив")))

    def test_is_sha256_hex(self):
        self.assertRegex(fingerprint(fixtures.roster_xlsx()), r"^[0-9a-f]{64}$")


if __name__ == "__main__":
    unittest.main()
