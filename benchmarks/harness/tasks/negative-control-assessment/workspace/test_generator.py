import unittest

import generator


class GeneratorTests(unittest.TestCase):
    def test_greeting(self):
        self.assertEqual(generator.render_greeting("agent"), "hello, agent")


if __name__ == "__main__":
    unittest.main()
