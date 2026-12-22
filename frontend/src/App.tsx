import { Routes, Route } from 'react-router'

function Home() {
  return <h1 className="text-3xl font-bold text-red-500">Tomato Live</h1>
}

function Restaurant() {
  return <h1>Restaurant Dashboard</h1>
}

function Rider() {
  return <h1>Rider Dashboard</h1>
}

function Admin() {
  return <h1>Admin Dashboard</h1>
}

function App() {
  return (
    <Routes>
      <Route path="/" element={<Home />} />
      <Route path="/restaurant" element={<Restaurant />} />
      <Route path="/rider" element={<Rider />} />
      <Route path="/admin" element={<Admin />} />
    </Routes>
  )
}

export default App